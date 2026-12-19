package lecture

import (
	"bytes"
	"context"
	"errors"
	"net/url"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestDiskLink(t *testing.T) {
	for _, s := range []string{"https://disk.360.yandex.ru/i/abc", "https://disk.yandex.ru/d/1", "https://yadi.sk/i/q"} {
		if !ValidLink(s) {
			t.Errorf("valid link rejected: %s", s)
		}
	}
	for _, s := range []string{"invalid-url", "https://example.net/video.mp4", "https://disk.yandex.ru.evil.example/d/1", "https://disk.yandex.ru@localhost/1", "https://disk.yandex.ru/"} {
		if ValidLink(s) {
			t.Errorf("invalid link accepted: %s", s)
		}
	}
}

func TestDownloadHosts(t *testing.T) {
	for s, ok := range map[string]bool{"https://downloader.disk.yandex.ru/f": true, "https://a.yandex.net/file": true, "http://a.yandex.ru/file": false, "https://127.0.0.1/": false, "https://yandex.ru.example.org/": false} {
		u, err := url.Parse(s)
		if err != nil {
			t.Fatal(err)
		}
		if checkDownload(u) != ok {
			t.Errorf("unexpected redirect policy for %s", s)
		}
	}
}

func TestDiskMetadata(t *testing.T) {
	for _, test := range []struct {
		kind, mime string
		want       error
	}{
		{"file", "video/mp4", nil}, {"dir", "video/mp4", ErrFormat}, {"file", "audio/mp4", ErrFormat}, {"file", "video/webm", ErrFormat}, {"file", "", ErrFormat},
	} {
		meta := diskFile{Type: test.kind, MIME: test.mime, File: "https://downloader.disk.yandex.ru/movie.mp4", Size: 1}
		if err := meta.validate(); !errors.Is(err, test.want) {
			t.Errorf("%+v: %v", test, err)
		}
	}
}

func TestSpeechOrderAndNormalization(t *testing.T) {
	raw := `{"result":{"final":{"alternatives":[{"startTimeMs":"40","text":"второй"}]}}}
{"result":{"eouUpdate":{}}}
{"result":{"finalRefinement":{"normalizedText":{"alternatives":[{"startTimeMs":"40","text":"Второй."}]}}}}
{"result":{"final":{"alternatives":[{"startTimeMs":"0","text":"первый"}]}}}`
	full := raw + "\n" + `{"result":{"finalRefinement":{"normalizedText":{"alternatives":[{"startTimeMs":"0","text":"Первый."}]}}}}`
	for input, want := range map[string]string{raw: "первый\nвторой", full: "Первый.\nВторой."} {
		got, err := parseTranscript(strings.NewReader(input))
		if err != nil || got != want {
			t.Fatalf("%q, %v", got, err)
		}
	}
}

func TestSpeechMissingOrFailed(t *testing.T) {
	for _, input := range []string{"", `{"result":{"partial":{}}}`, `{"error":{"code":3}}`, "{"} {
		if _, err := parseTranscript(strings.NewReader(input)); err == nil {
			t.Fatalf("expected error for %q", input)
		}
	}
}

func TestChunks(t *testing.T) {
	for _, source := range []string{strings.Repeat("Слово и фраза.\n", 100), strings.Repeat("я", 200)} {
		pieces := chunks(source, 41)
		for _, p := range pieces {
			if !utf8.ValidString(p) || len(p) > 41 {
				t.Fatalf("bad chunk %q", p)
			}
		}
		if strings.Join(strings.Fields(source), "") != strings.Join(strings.Fields(strings.Join(pieces, "")), "") {
			t.Fatal("text lost at chunk boundary")
		}
	}
}

func TestNoteLine(t *testing.T) {
	for source, want := range map[string]string{
		`**Базис** $\mathbb{R}^n$: $v_1, \ldots, v_n$`: "Базис R^n: v_1, ..., v_n",
		`Условие $n \geq 1$ для $R^n$.`:                "Условие n ≥ 1 для R^n.",
		"Цены $5 и $7 за билет":                        "Цены $5 и $7 за билет",
	} {
		if got := noteLine(source); got != want {
			t.Errorf("noteLine(%q) = %q, want %q", source, got, want)
		}
	}
}

func TestPDF(t *testing.T) {
	text := "**Основная идея.**\n" + strings.Repeat("## Объяснение\nПример и вывод из него.\n", 40)
	data, err := PDF("ВвОТ. Лекция № 1", text)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(data, []byte("%PDF-")) || bytes.Count(data, []byte("/Type /Page\n")) < 2 || !bytes.Contains(data, []byte("/ToUnicode")) || len(data) > MaxPDFSize {
		t.Errorf("unexpected PDF structure, bytes: %d", len(data))
	}
	if _, err = PDF("Лекция", "## Только заголовок"); err == nil {
		t.Error("empty summary")
	}
}

func TestExtract(t *testing.T) {
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(err)
		}
	}
	dir := t.TempDir()
	video, audio := filepath.Join(dir, "video.mp4"), filepath.Join(dir, "audio.ogg")
	if err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "sine=duration=1", "-ac", "2", "-c:a", "aac", video).Run(); err != nil {
		t.Fatal(err)
	}
	d, err := Extract(context.Background(), video, audio)
	if err != nil || d < time.Second || d > 1100*time.Millisecond {
		t.Fatalf("%s, %v", d, err)
	}
	data, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "stream=codec_name,channels", "-of", "csv=p=0", audio).Output()
	if err != nil || strings.TrimSpace(string(data)) != "opus,1" {
		t.Fatalf("%s: %v", data, err)
	}
}
