package entity

import (
	"bytes"
	"errors"
	"fmt"
	"testing"

	"modelorg-api/internal/model"
	"modelorg-api/internal/service/system"

	"gorm.io/gorm"
)

func TestPersonalSignatureSnapshotsAgainstPostgres(t *testing.T) {
	transaction := isolatedEntityTransactions(t)
	if err := transaction(func(tx *gorm.DB) error {
		user := model.User{Username: "signature_test", Nickname: "签名测试", PasswordHash: "test", Status: 1}
		if err := tx.Create(&user).Error; err != nil {
			return err
		}
		actor := system.Actor{UID: user.ID, IsSuper: true}
		strokes := [][]SignaturePoint{{{X: .1, Y: .1}, {X: .5, Y: .8}}}
		archive, err := SavePersonalSignature(tx, user.ID, PersonalSignatureInput{Strokes: strokes})
		if err != nil {
			return err
		}
		entity, err := CreateEntity(tx, user.ID, CreateInput{Name: "签名测试", APIName: "signature_test"})
		if err != nil {
			return err
		}
		draft, err := OpenDesignDraft(tx, entity.ID, user.ID)
		if err != nil {
			return err
		}
		snapshot, err := decodeDesignSnapshot(draft.DesignJSON)
		if err != nil {
			return err
		}
		snapshot.Fields = append(snapshot.Fields, model.EntityField{ID: -1, EntityID: entity.ID, Field: "signature", Label: "签名", Type: "signature", Status: 1, PropsJSON: model.JSONObject{"signature_mode": "handwritten", "allow_stored_signature": true}, ValidateJSON: model.JSONObject{"required": true}})
		saved, err := SaveDesignDraft(tx, entity.ID, user.ID, draft.Revision, *snapshot)
		if err != nil {
			return err
		}
		plan, err := PreviewDesignDraft(tx, entity.ID, saved.Revision)
		if err != nil {
			return err
		}
		for _, ddl := range plan.DDL {
			if err := tx.Exec(ddl).Error; err != nil {
				return err
			}
		}
		plan, err = PreviewDesignDraft(tx, entity.ID, saved.Revision)
		if err != nil {
			return err
		}
		if _, err := PublishDesignDraft(tx, entity.ID, user.ID, saved.Revision, plan.Fingerprint); err != nil {
			return err
		}
		live, err := GetEntity(tx, entity.ID)
		if err != nil {
			return err
		}
		intent := SignatureIntent{Source: "stored", StoredRevision: archive.Revision, RequestID: "stored-signature-test"}
		record, err := CreateRecord(tx, live.Entity, live.Fields, user.ID, 0, true, map[string]any{"title": "签名合同", "signature": intent})
		if err != nil {
			return err
		}
		var signature model.RecordSignature
		if err := tx.First(&signature, "record_id = ? AND entity_id = ?", record, entity.ID).Error; err != nil {
			return err
		}
		read, err := ReadRecordSignature(tx, signature.ID, actor, 0)
		if err != nil {
			return err
		}
		if !bytes.Equal(read.Image, archive.Image) || read.SignerUID != user.ID {
			return errors.New("signature snapshot does not match archive")
		}
		if _, err := CreateRecord(tx, live.Entity, live.Fields, user.ID, 0, true, map[string]any{"title": "重放", "signature": intent}); err == nil {
			return errors.New("signature replay accepted")
		}
		if _, err := DeletePersonalSignature(tx, user.ID, archive.Revision); err != nil {
			return err
		}
		intent.RequestID = "stale-signature-test"
		if _, err := CreateRecord(tx, live.Entity, live.Fields, user.ID, 0, true, map[string]any{"title": "已删除存档", "signature": intent}); !errors.Is(err, ErrSignatureConflict) {
			return fmt.Errorf("deleted archive accepted or wrong error: %v", err)
		}
		after, err := ReadRecordSignature(tx, signature.ID, actor, 0)
		if err != nil || !bytes.Equal(after.Image, read.Image) {
			return errors.New("historical signature changed")
		}
		var count int64
		if err := tx.Table(EntityTableName(entity.APIName)).Count(&count).Error; err != nil {
			return err
		}
		if count != 1 {
			return fmt.Errorf("failed signature submission created records: %d", count)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
