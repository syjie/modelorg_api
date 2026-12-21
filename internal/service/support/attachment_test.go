package support

import (
	"errors"
	"regexp"
	"strings"
	"testing"
)

func TestSanitizeOriginalName(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{in: `C:\docs\report.pdf`, want: "report.pdf"},
		{in: "/tmp/测试 文件.docx", want: "测试 文件.docx"},
		{in: "a\x00b\nc.txt", want: "abc.txt"},
		{in: "..", want: ""},
		{in: "   ", want: ""},
		{in: "plain", want: "plain"},
	}
	for _, tt := range tests {
		if got := sanitizeOriginalName(tt.in); got != tt.want {
			t.Fatalf("sanitizeOriginalName(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
	long := strings.Repeat("中", 300) + ".txt"
	got := sanitizeOriginalName(long)
	if len([]rune(got)) != 255 {
		t.Fatalf("长期文件名应截断为 255 个字符，got %d", len([]rune(got)))
	}
}

func TestNormalizeExt(t *testing.T) {
	tests := []struct {
		name    string
		want    string
		wantErr error
	}{
		{name: "a.PNG", want: "png"},
		{name: "archive.tar.GZ", want: "gz"},
		{name: "README", want: ""},
		{name: ".bashrc", want: ""},
		{name: "trailing.", want: ""},
		{name: "bad ext.txt", want: "txt"},
		{name: "a.bad ext", wantErr: ErrInvalidExtension},
		{name: "a.中文", wantErr: ErrInvalidExtension},
		{name: "a." + strings.Repeat("x", 17), wantErr: ErrInvalidExtension},
		{name: "..", wantErr: ErrInvalidFileName},
	}
	for _, tt := range tests {
		got, err := normalizeExt(tt.name)
		if tt.wantErr != nil {
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("normalizeExt(%q) error = %v, want %v", tt.name, err, tt.wantErr)
			}
			continue
		}
		if err != nil || got != tt.want {
			t.Fatalf("normalizeExt(%q) = %q, %v; want %q", tt.name, got, err, tt.want)
		}
	}
}

func TestGenerateStoredName(t *testing.T) {
	re := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}\.png$`)
	first, err := generateStoredName("PNG")
	if err != nil {
		t.Fatalf("generateStoredName error = %v", err)
	}
	if !re.MatchString(first) {
		t.Fatalf("stored name %q 不符合 UUID v4 + 扩展名格式", first)
	}
	second, err := generateStoredName("png")
	if err != nil {
		t.Fatalf("generateStoredName error = %v", err)
	}
	if first == second {
		t.Fatalf("两次生成的文件名不应相同：%s", first)
	}
	noExt, err := generateStoredName("")
	if err != nil {
		t.Fatalf("generateStoredName(\"\") error = %v", err)
	}
	if strings.Contains(noExt, ".") {
		t.Fatalf("无扩展名文件名不应带点：%s", noExt)
	}
	if _, err := generateStoredName("bad ext"); !errors.Is(err, ErrInvalidExtension) {
		t.Fatalf("非法扩展名应报错，got %v", err)
	}
}

func TestSafeJoin(t *testing.T) {
	dir := t.TempDir()
	got, err := safeJoin(dir, "2026/12/a.txt")
	if err != nil {
		t.Fatalf("safeJoin error = %v", err)
	}
	if !strings.HasPrefix(got, dir) || !strings.HasSuffix(got, "a.txt") {
		t.Fatalf("safeJoin = %q, want under %q", got, dir)
	}
	for _, bad := range []string{"", "../escape.txt", "/etc/passwd", "a/../../b"} {
		if _, err := safeJoin(dir, bad); !errors.Is(err, ErrInvalidStoragePath) {
			t.Fatalf("safeJoin(%q) error = %v, want ErrInvalidStoragePath", bad, err)
		}
	}
}

func TestUniquePositiveIDs(t *testing.T) {
	got := uniquePositiveIDs([]int64{3, 0, -1, 1, 3, 2})
	want := []int64{3, 1, 2}
	if len(got) != len(want) {
		t.Fatalf("uniquePositiveIDs = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("uniquePositiveIDs = %v, want %v", got, want)
		}
	}
}
