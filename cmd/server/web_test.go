package main

import (
	"context"
	"errors"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"lecture-notes/internal/jobs"
)

const sampleID = "9a7a5dfd-079d-42fc-843e-330fbaad9911"

type testStore struct {
	list []jobs.Job
	key  string
	err  error
}

func (s *testStore) Create(_ context.Context, title, link string) (jobs.Job, error) {
	if s.err != nil {
		return jobs.Job{}, s.err
	}
	j := jobs.Job{ID: sampleID, Title: title, URL: link, Status: jobs.Queued}
	s.list = append(s.list, j)
	return j, nil
}
func (s *testStore) List(context.Context) ([]jobs.Job, error) { return s.list, s.err }
func (s *testStore) PDFKey(_ context.Context, id string) (string, error) {
	if id != sampleID {
		return "", nil
	}
	return s.key, s.err
}

func request(site website, method, path string, form url.Values) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
	if method == "POST" {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	w := httptest.NewRecorder()
	routes("web", nil, site).ServeHTTP(w, req)
	return w
}

func TestCreateJob(t *testing.T) {
	for _, tc := range []struct {
		title, link string
		want        int
		message     string
	}{
		{"   ", "invalid-url", 422, "Введите название лекции"},
		{"Теория игр", "  ", 422, "Добавьте ссылку на видео"},
		{"  Теория игр ", " invalid-url ", 303, ""},
	} {
		store := &testStore{}
		w := request(website{store: store}, "POST", "/jobs", url.Values{"title": {tc.title}, "url": {tc.link}})
		if w.Code != tc.want {
			t.Fatal(w.Code)
		}
		if tc.want == 303 {
			if len(store.list) != 1 || store.list[0].URL != "invalid-url" || store.list[0].Title != "Теория игр" || w.Header().Get("Location") != "/jobs" {
				t.Fatal(store.list, w.Header())
			}
		} else if len(store.list) != 0 || !strings.Contains(w.Body.String(), tc.message) || !strings.Contains(w.Body.String(), strings.TrimSpace(tc.title+tc.link)) {
			t.Fatal("не показана ошибка рядом с сохранёнными данными")
		}
	}
}

func TestHistory(t *testing.T) {
	for _, status := range []string{jobs.Queued, jobs.Running, jobs.Failed, jobs.Success} {
		j := jobs.Job{ID: sampleID, Created: time.Date(2026, 1, 1, 22, 10, 40, 0, time.UTC), Title: "<script>alert(1)</script>", URL: "javascript:alert(2)", Status: status, Reason: "Проверочная ошибка"}
		store := &testStore{list: []jobs.Job{j}}
		w := request(website{store: store}, "GET", "/jobs", nil)
		h := w.Body.String()
		if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal(w.Code)
		}
		for _, text := range []string{j.ID, "02.01.2026 в 01:10", status, "&lt;script&gt;", j.URL} {
			if !strings.Contains(h, text) {
				t.Errorf("нет %q", text)
			}
		}
		if strings.Contains(h, "<script>") || strings.Contains(h, `href="javascript:`) {
			t.Fatal("небезопасный ввод")
		}
		if strings.Contains(h, "/jobs/"+sampleID+"/pdf") != (status == jobs.Success) || strings.Contains(h, j.Reason) != (status == jobs.Failed) {
			t.Fatal(status)
		}
	}
}

func TestDownload(t *testing.T) {
	key := "pdf/" + sampleID + "/2.pdf"
	for _, tc := range []struct {
		key  string
		want int
	}{
		{"", 404}, {"tmp/" + sampleID + "/audio.ogg", 404}, {"pdf/other/2.pdf", 404}, {"pdf/" + sampleID + "/../2.pdf", 404}, {key, 200},
	} {
		called := false
		site := website{store: &testStore{key: tc.key}, download: func(_ context.Context, k string) ([]byte, error) {
			called = true
			if k != key {
				t.Fatal(k)
			}
			return []byte("%PDF-1.7\n"), nil
		}}
		w := request(site, "GET", "/jobs/"+sampleID+"/pdf?key=tmp/other", nil)
		if w.Code != tc.want || called != (tc.want == 200) {
			t.Fatal(tc.key, w.Code)
		}
		if called && (w.Header().Get("Content-Type") != "application/pdf" || !strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment;") || w.Body.String() != "%PDF-1.7\n") {
			t.Fatal(w.Header())
		}
	}
}

func TestWebStoreFailure(t *testing.T) {
	site := website{store: &testStore{err: errors.New("technical details")}}
	for _, w := range []*httptest.ResponseRecorder{
		request(site, "GET", "/jobs", nil),
		request(site, "POST", "/jobs", url.Values{"title": {"Лекция"}, "url": {"invalid-url"}}),
		request(site, "GET", "/jobs/"+sampleID+"/pdf", nil),
	} {
		if w.Code != 503 || strings.Contains(w.Body.String(), "technical details") {
			t.Fatal(w.Code)
		}
	}
}
