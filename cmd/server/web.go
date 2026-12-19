package main

import (
	"bytes"
	"context"
	"embed"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"

	"lecture-notes/internal/jobs"
	"lecture-notes/internal/lecture"
)

type repository interface {
	Create(context.Context, string, string) (jobs.Job, error)
	List(context.Context) ([]jobs.Job, error)
	PDFKey(context.Context, string) (string, error)
}

type website struct {
	store    repository
	download func(context.Context, string) ([]byte, error)
}

type page struct {
	History                       bool
	Jobs                          []jobs.Job
	Title, URL                    string
	TitleError, URLError, Message string
}

//go:embed views/*.html
var views embed.FS

//go:embed static
var assets embed.FS

var moscow = time.FixedZone("МСК", 3*60*60)
var pages = template.Must(template.New("site").Funcs(template.FuncMap{
	"date":     func(t time.Time) string { return t.In(moscow).Format("02.01.2006 в 15:04") },
	"iso":      func(t time.Time) string { return t.Format(time.RFC3339) },
	"diskLink": lecture.ValidLink,
	"success":  func(s string) bool { return s == jobs.Success },
	"failed":   func(s string) bool { return s == jobs.Failed },
}).ParseFS(views, "views/*.html"))

func (s website) register(mux *http.ServeMux) {
	mux.HandleFunc("GET /static/{file}", func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("file")
		if strings.Contains(name, "/") || name == "." || name == ".." {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "public, max-age=86400")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if strings.HasSuffix(name, ".woff2") {
			w.Header().Set("Content-Type", "font/woff2")
		}
		http.ServeFileFS(w, r, assets, "static/"+name)
	})
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) { render(w, http.StatusOK, page{}) })
	mux.Handle("POST /jobs", http.NewCrossOriginProtection().Handler(http.HandlerFunc(s.create)))
	mux.HandleFunc("GET /jobs", s.history)
	mux.HandleFunc("GET /jobs/{id}/pdf", s.pdf)
}

func render(w http.ResponseWriter, status int, data page) {
	var buf bytes.Buffer
	if err := pages.ExecuteTemplate(&buf, "site.html", data); err != nil {
		log.Printf("Ошибка шаблона: %T", err)
		http.Error(w, "Не удалось открыть страницу", http.StatusInternalServerError)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Robots-Tag", "noindex, nofollow")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; font-src 'self'; img-src data:; form-action 'self'; base-uri 'none'; frame-ancestors 'none'")
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}

func (s website) create(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		render(w, http.StatusBadRequest, page{Message: "Не удалось прочитать форму. Проверьте данные и повторите отправку."})
		return
	}
	data := page{Title: strings.TrimSpace(r.PostForm.Get("title")), URL: strings.TrimSpace(r.PostForm.Get("url"))}
	if data.Title == "" {
		data.TitleError = "Введите название лекции"
	}
	if data.URL == "" {
		data.URLError = "Добавьте ссылку на видео"
	}
	if data.TitleError != "" || data.URLError != "" {
		render(w, http.StatusUnprocessableEntity, data)
		return
	}
	_, err := s.store.Create(r.Context(), data.Title, data.URL)
	if err != nil {
		log.Printf("Ошибка записи задачи: %T", err)
		data.Message = "Не удалось подтвердить создание задачи. Проверьте список задач перед повторной отправкой."
		render(w, http.StatusServiceUnavailable, data)
		return
	}
	http.Redirect(w, r, "/jobs", http.StatusSeeOther)
}

func (s website) history(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	list, err := s.store.List(ctx)
	if err != nil {
		log.Printf("Ошибка загрузки задач: %T", err)
		render(w, http.StatusServiceUnavailable, page{History: true, Message: "Не удалось получить список задач. Обновите страницу через минуту."})
		return
	}
	render(w, http.StatusOK, page{History: true, Jobs: list})
}

var pdfName = regexp.MustCompile(`^[1-9][0-9]*\.pdf$`)

func (s website) pdf(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	id := r.PathValue("id")
	parsed, err := uuid.Parse(id)
	if err != nil || parsed.String() != id {
		http.NotFound(w, r)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	key, err := s.store.PDFKey(ctx, id)
	if err != nil {
		http.Error(w, "Не удалось проверить статус задачи", http.StatusServiceUnavailable)
		return
	}
	// Даже при повреждении записи нельзя скачать объект из другого каталога.
	name, ok := strings.CutPrefix(key, "pdf/"+id+"/")
	if !ok || !pdfName.MatchString(name) {
		http.Error(w, "Конспект не найден или ещё не готов", http.StatusNotFound)
		return
	}
	data, err := s.download(ctx, key)
	if err != nil || len(data) > lecture.MaxPDFSize || !bytes.HasPrefix(data, []byte("%PDF-")) {
		log.Printf("Документ задачи %s недоступен: %T", id, err)
		http.Error(w, "Не удалось скачать конспект. Попробуйте позже.", http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="lecture-%s.pdf"`, id))
	_, _ = w.Write(data)
}
