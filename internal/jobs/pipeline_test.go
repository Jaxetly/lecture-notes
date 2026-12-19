package jobs

import (
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"lecture-notes/internal/lecture"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// Проверяем реальную работу с ключами, включая предыдущую версию задачи.
// Подменяем только транспорт, чтобы тест не затрагивал объекты в облаке.
func TestCleanupObjects(t *testing.T) {
	previous := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = previous })
	p := CloudPipeline{Cloud: lecture.Cloud{Bucket: "test"}}
	j := running("one", "cleanup")
	now := time.Now()
	j.Finished = &now
	j.Status = Success
	j.PDF = "pdf/one/2.pdf"
	var deleted []string
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		var body string
		code := http.StatusOK
		switch r.Method {
		case "GET":
			switch r.URL.Query().Get("prefix") {
			case "tmp/one/":
				body = "<ListBucketResult><Contents><Key>tmp/one/1/audio.ogg</Key></Contents></ListBucketResult>"
			case "pdf/one/":
				body = "<ListBucketResult><Contents><Key>pdf/one/1.pdf</Key></Contents><Contents><Key>pdf/one/2.pdf</Key></Contents></ListBucketResult>"
			default:
				t.Fatalf("лишний запрос %s", r.URL)
			}
		case "DELETE":
			deleted = append(deleted, r.URL.Path)
			code = http.StatusNoContent
			if strings.HasSuffix(r.URL.Path, "audio.ogg") {
				code = http.StatusNotFound
			}
		default:
			t.Fatalf("неожиданный метод %s", r.Method)
		}
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	})
	if err := p.Cleanup(t.Context(), j); err != nil {
		t.Fatal(err)
	}
	want := []string{"/test/tmp/one/1/audio.ogg", "/test/pdf/one/1.pdf"}
	if !slices.Equal(deleted, want) {
		t.Fatal(deleted)
	}
	deleted = nil
	j.fail(now, "Ошибка обработки")
	if err := p.Cleanup(t.Context(), j); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(deleted, append(want, "/test/pdf/one/2.pdf")) {
		t.Fatal(deleted)
	}
}

func TestCloudRejectsWrongLink(t *testing.T) {
	j := running("one", "prepare")
	j.URL = "invalid-url"
	if _, err := (CloudPipeline{}).Step(t.Context(), &j); err != lecture.ErrLink {
		t.Fatal(err)
	}
}
