package entity

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"regexp"
	"strconv"

	"modelorg-api/internal/audit"
	"modelorg-api/internal/model"
	"modelorg-api/internal/pkg/apptime"
	"modelorg-api/internal/service/system"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

// SignaturePoint is a normalized pointer coordinate captured by the signature pad.
type SignaturePoint struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// SignatureIntent describes one explicit signature confirmation. It contains no
// uploaded image or caller-provided signer identity.
type SignatureIntent struct {
	RequestID      string             `json:"request_id"`
	Source         string             `json:"source"`
	StoredRevision int64              `json:"stored_revision"`
	Strokes        [][]SignaturePoint `json:"strokes"`
}

// PersonalSignatureInput is the user's optimistic-concurrency archive update.
type PersonalSignatureInput struct {
	ExpectedRevision int64              `json:"expected_revision"`
	Strokes          [][]SignaturePoint `json:"strokes"`
}

var signatureRequestID = regexp.MustCompile(`^[a-zA-Z0-9_-]{12,64}$`)

// ErrSignatureConflict indicates that the personal archive changed since confirmation.
var ErrSignatureConflict = errors.New("签名存档已变更，请重新确认")

func privateSignatureDB(db *gorm.DB) *gorm.DB {
	return db.Session(&gorm.Session{Logger: logger.Default.LogMode(logger.Silent)})
}

// GetPersonalSignature reads only the signed-in user's archive.
func GetPersonalSignature(db *gorm.DB, uid int64) (*model.UserSignature, error) {
	var record model.UserSignature
	err := privateSignatureDB(db).First(&record, "user_id = ?", uid).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return &model.UserSignature{}, nil
	}
	if err != nil {
		return nil, err
	}
	return &record, nil
}

// SavePersonalSignature renders hand-drawn strokes on the server and advances
// the archive revision.
func SavePersonalSignature(db *gorm.DB, uid int64, input PersonalSignatureInput) (*model.UserSignature, error) {
	data, err := renderSignature(input.Strokes)
	if err != nil {
		return nil, err
	}
	return writePersonalSignature(db, uid, input.ExpectedRevision, data, true)
}

// DeletePersonalSignature removes the archive image but preserves its revision
// sequence and all previously signed records.
func DeletePersonalSignature(db *gorm.DB, uid, expected int64) (*model.UserSignature, error) {
	return writePersonalSignature(db, uid, expected, nil, false)
}

func writePersonalSignature(db *gorm.DB, uid, expected int64, data []byte, active bool) (*model.UserSignature, error) {
	var saved model.UserSignature
	err := privateSignatureDB(db).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtext(?))", fmt.Sprintf("user_signature:%d", uid)).Error; err != nil {
			return err
		}
		current, err := GetPersonalSignature(tx, uid)
		if err != nil {
			return err
		}
		if current.Revision != expected {
			return ErrSignatureConflict
		}
		saved = model.UserSignature{UserID: uid, Revision: expected + 1, Active: active, Image: data, UpdateTime: apptime.FromDB(tx)}
		if err := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "user_id"}},
			DoUpdates: clause.AssignmentColumns([]string{"revision", "active", "image", "update_time"}),
		}).Create(&saved).Error; err != nil {
			return err
		}
		return audit.Record(tx, saved.TableName(), uid, model.LogEventUpdate, "revision", strconv.FormatInt(expected, 10), strconv.FormatInt(saved.Revision, 10), uid)
	})
	return &saved, err
}

func renderSignature(strokes [][]SignaturePoint) ([]byte, error) {
	const width, height = 600, 240
	if len(strokes) == 0 || len(strokes) > 128 {
		return nil, errors.New("请手写签名")
	}
	canvas := image.NewRGBA(image.Rect(0, 0, width, height))
	ink := color.RGBA{R: 24, G: 32, B: 44, A: 255}
	points, segments, distance := 0, 0, 0
	drawDot := func(x, y int) {
		for dy := -2; dy <= 2; dy++ {
			for dx := -2; dx <= 2; dx++ {
				if dx*dx+dy*dy <= 4 {
					canvas.SetRGBA(x+dx, y+dy, ink)
				}
			}
		}
	}
	for _, stroke := range strokes {
		points += len(stroke)
		if points > 8192 {
			return nil, errors.New("签名笔画过多")
		}
		var last SignaturePoint
		for index, point := range stroke {
			if math.IsNaN(point.X) || math.IsNaN(point.Y) || point.X < 0 || point.X > 1 || point.Y < 0 || point.Y > 1 {
				return nil, errors.New("签名坐标无效")
			}
			x, y := point.X*float64(width-1), point.Y*float64(height-1)
			if index == 0 {
				drawDot(int(x), int(y))
			} else {
				previousX, previousY := last.X*float64(width-1), last.Y*float64(height-1)
				steps := int(math.Ceil(math.Hypot(x-previousX, y-previousY)))
				if steps > 0 {
					distance += steps
					if distance > 100000 {
						return nil, errors.New("签名路径超出限制")
					}
					segments++
					for step := 0; step <= steps; step++ {
						p := float64(step) / float64(steps)
						drawDot(int(previousX+(x-previousX)*p), int(previousY+(y-previousY)*p))
					}
				}
			}
			last = point
		}
	}
	if segments == 0 {
		return nil, errors.New("请手写完整签名")
	}
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, canvas); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

type pendingSignature struct {
	field  model.EntityField
	intent SignatureIntent
	image  []byte
}

// prepareSignatureInputs replaces transient strokes with a presence marker
// before rules run. Raw signature content must never enter a business record,
// formula or ordinary audit payload.
func prepareSignatureInputs(db *gorm.DB, fields []model.EntityField, values, previous map[string]any, uid int64) ([]pendingSignature, error) {
	pending := make([]pendingSignature, 0)
	for _, field := range fields {
		if field.Type != "signature" || field.Status != model.FieldStatusEnabled {
			continue
		}
		if deferSerials(db) {
			delete(values, field.Field)
			continue
		}
		raw, present := values[field.Field]
		if !present || isEmpty(raw) {
			continue
		}
		if previous != nil && sameJSONValue(raw, previous[field.Field]) {
			continue
		}
		data, err := json.Marshal(raw)
		if err != nil {
			return nil, err
		}
		var intent SignatureIntent
		if err := json.Unmarshal(data, &intent); err != nil || !signatureRequestID.MatchString(intent.RequestID) {
			return nil, fieldValidationError(field.Label, "须本人确认手写签名")
		}
		var imageData []byte
		switch intent.Source {
		case "drawn":
			imageData, err = renderSignature(intent.Strokes)
		case "stored":
			if field.PropsJSON["allow_stored_signature"] == false || len(intent.Strokes) != 0 {
				return nil, fieldValidationError(field.Label, "此场景仅允许现场签署")
			}
			var stored model.UserSignature
			err = privateSignatureDB(db).Clauses(clause.Locking{Strength: "SHARE"}).
				First(&stored, "user_id = ?", uid).Error
			if errors.Is(err, gorm.ErrRecordNotFound) || err == nil && (!stored.Active || stored.Revision != intent.StoredRevision || len(stored.Image) == 0) {
				return nil, ErrSignatureConflict
			}
			imageData = stored.Image
		default:
			return nil, fieldValidationError(field.Label, "请选择现场签名或本人存档")
		}
		if err != nil {
			return nil, err
		}
		pending = append(pending, pendingSignature{field: field, intent: intent, image: imageData})
		values[field.Field] = int64(1) // presence marker, replaced inside the transaction
	}
	return pending, nil
}

func resolveSignatureWrites(tx *gorm.DB, e *model.Entity, recordID, uid int64, values map[string]any, pending []pendingSignature) error {
	for _, write := range pending {
		if isEmpty(values[write.field.Field]) {
			return fieldValidationError(write.field.Label, "签署状态已变化")
		}
		record := model.RecordSignature{EntityID: e.ID, FieldID: write.field.ID, RecordID: recordID, SignerUID: uid,
			RequestID: write.intent.RequestID, Source: write.intent.Source, SignedAt: apptime.FromDB(tx), Image: write.image}
		result := privateSignatureDB(tx).Clauses(clause.OnConflict{DoNothing: true}).Create(&record)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return fieldValidationError(write.field.Label, "签署确认已使用，请重新签名")
		}
		values[write.field.Field] = record.ID
		if err := audit.Record(tx, record.TableName(), record.ID, model.LogEventAdd, "source", "", record.Source, uid); err != nil {
			return err
		}
	}
	return nil
}

// ReadRecordSignature enforces record and field authorization on every image read.
func ReadRecordSignature(db *gorm.DB, signatureID int64, actor system.Actor, deptID int64) (*model.RecordSignature, error) {
	var snapshot model.RecordSignature
	if err := privateSignatureDB(db).First(&snapshot, signatureID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNoPermission
		}
		return nil, err
	}
	if err := system.CheckRuntimeEntityAccess(db, actor, snapshot.EntityID); err != nil {
		return nil, err
	}
	detail, err := GetEntity(db, snapshot.EntityID)
	if err != nil {
		return nil, err
	}
	policy, err := LoadRuntimeFieldPolicy(db, detail.Entity, detail.Fields, actor.UID, actor.IsSuper)
	if err != nil {
		return nil, err
	}
	readable := false
	for _, field := range detail.Fields {
		if field.ID == snapshot.FieldID && field.Type == "signature" && field.Status == model.FieldStatusEnabled &&
			FieldValueReadable(policy, detail.Fields, field.Field) {
			readable = true
			break
		}
	}
	if !readable {
		return nil, ErrNoPermission
	}
	if _, err := GetRecord(db, detail.Entity, detail.Fields, detail.Relations, snapshot.RecordID, actor.UID, deptID, actor.IsSuper); err != nil {
		return nil, err
	}
	return &snapshot, nil
}

// ValidateSignatureCandidate validates a transient form confirmation without
// reading a personal archive or persisting a snapshot. Formal writes recheck
// the archive revision and signer in the record transaction.
func ValidateSignatureCandidate(value any) error {
	if id, err := toInt64Safe(value); err == nil && id > 0 {
		return nil
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	var intent SignatureIntent
	if err := json.Unmarshal(raw, &intent); err != nil || !signatureRequestID.MatchString(intent.RequestID) {
		return errors.New("须本人确认手写签名")
	}
	switch intent.Source {
	case "drawn":
		_, err := renderSignature(intent.Strokes)
		return err
	case "stored":
		if intent.StoredRevision > 0 && len(intent.Strokes) == 0 {
			return nil
		}
	}
	return errors.New("签名确认内容无效")
}

// ReadSignatureSnapshotForAuthorizedRecord is used after the workflow service
// has authorized the instance record and the specific signature field.
func ReadSignatureSnapshotForAuthorizedRecord(db *gorm.DB, signatureID, entityID, recordID, fieldID int64) (*model.RecordSignature, error) {
	var snapshot model.RecordSignature
	if err := privateSignatureDB(db).Where("id = ? AND entity_id = ? AND record_id = ? AND field_id = ?", signatureID, entityID, recordID, fieldID).First(&snapshot).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNoPermission
		}
		return nil, err
	}
	return &snapshot, nil
}

// FinalizeDraftSignatures confirms signatures at the first formal submission of
// a managed workflow draft. The workflow checks start-node field permissions;
// entity create permissions and record ownership are checked here again.
func FinalizeDraftSignatures(tx *gorm.DB, e *model.Entity, fields []model.EntityField, recordID, uid, deptID int64, super bool, patch map[string]any) error {
	var signatureFields []model.EntityField
	for _, field := range fields {
		if field.Type == "signature" && field.Status == model.FieldStatusEnabled {
			signatureFields = append(signatureFields, field)
		}
	}
	if len(signatureFields) == 0 && len(patch) == 0 {
		return nil
	}
	if err := CanAccessEntity(tx, e, uid, super, "can_create"); err != nil {
		return err
	}
	policy, err := LoadRuntimeFieldPolicyForOperation(tx, e, fields, uid, super, "can_create")
	if err != nil {
		return err
	}
	allowed := fieldIndex(signatureFields)
	values := cloneMap(patch)
	for code := range values {
		if _, ok := allowed[code]; !ok || !policy.CanWrite(code) {
			return ErrNoPermission
		}
	}
	table := EntityTableName(e.APIName)
	var old map[string]any
	if err := recordScope(tx, e, uid, deptID, super).Table(table).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("id = ? AND is_deleted = 0", recordID).Find(&old).Error; err != nil {
		return err
	}
	if len(old) == 0 {
		return ErrRecordNotFound
	}
	pending, err := prepareSignatureInputs(tx, signatureFields, values, old, uid)
	if err != nil {
		return err
	}
	if err := resolveSignatureWrites(tx, e, recordID, uid, values, pending); err != nil {
		return err
	}
	for _, field := range signatureFields {
		value := old[field.Field]
		if submitted, exists := values[field.Field]; exists {
			value = submitted
		}
		if err := validateFieldValue(&field, value); err != nil {
			return err
		}
	}
	for _, write := range pending {
		code := write.field.Field
		if err := tx.Table(table).Where("id = ?", recordID).UpdateColumn(code, values[code]).Error; err != nil {
			return err
		}
		if err := audit.Record(tx, table, recordID, model.LogEventUpdate, code, toStr(old[code]), toStr(values[code]), uid); err != nil {
			return err
		}
	}
	return nil
}
