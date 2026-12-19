// Команда server запускает один из двух приватных HTTP-контейнеров.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"time"

	"lecture-notes/internal/jobs"
	"lecture-notes/internal/lecture"

	"github.com/ydb-platform/ydb-go-sdk/v3"
	yc "github.com/ydb-platform/ydb-go-yc-metadata"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	mode := os.Getenv("MODE")
	if mode != "web" && mode != "worker" {
		return errors.New("неизвестный режим MODE")
	}
	prefix := os.Getenv("TABLE_PREFIX")
	if mode == "worker" {
		for _, tool := range []string{"ffmpeg", "ffprobe"} {
			if _, err := exec.LookPath(tool); err != nil {
				return err
			}
		}
		if info, err := os.Stat(os.Getenv("VIDEO_DIR")); err != nil || !info.IsDir() {
			return errors.New("не удалось открыть каталог видеозаписей")
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	creds := yc.NewInstanceServiceAccount()
	db, err := ydb.Open(ctx, os.Getenv("YDB_ENDPOINT"), yc.WithInternalCA(), ydb.WithCredentials(creds))
	if err != nil {
		return errors.New("не удалось открыть YDB")
	}
	defer db.Close(context.Background())

	store, err := jobs.NewStore(db, prefix)
	if err != nil {
		return err
	}
	handle := store.Health
	if mode == "worker" {
		c := lecture.Cloud{Folder: os.Getenv("FOLDER_ID"), Bucket: os.Getenv("BUCKET")}
		if c.Folder == "" || c.Bucket == "" {
			return errors.New("не заданы FOLDER_ID и BUCKET")
		}
		handle = func(ctx context.Context) error {
			cloud := c
			token, err := creds.Token(ctx)
			if err != nil {
				return err
			}
			cloud.Token = token
			w := jobs.Worker{Store: store, Pipeline: jobs.CloudPipeline{Cloud: cloud, VideoDir: os.Getenv("VIDEO_DIR")}}
			return w.Tick(ctx)
		}
	}
	s := &http.Server{
		Addr: ":" + os.Getenv("PORT"), ReadHeaderTimeout: 5 * time.Second,
		Handler: routes(mode, handle),
	}
	return s.ListenAndServe()
}

func routes(mode string, handle func(context.Context) error) http.Handler {
	mux := http.NewServeMux()
	timeout := 10 * time.Second
	if mode == "worker" {
		timeout = 210 * time.Second
	}
	check := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		ctx, cancel := context.WithTimeout(r.Context(), timeout)
		defer cancel()
		if err := handle(ctx); err != nil {
			log.Printf("Ошибка запроса %T, transport=%t, timeout=%t", err, ydb.IsTransportError(err), errors.Is(err, context.DeadlineExceeded))
			http.Error(w, "Сервис временно недоступен", http.StatusServiceUnavailable)
			return
		}
		if mode == "worker" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintln(w, `{"status":"ok"}`)
	}
	if mode == "worker" {
		mux.HandleFunc("POST /tick", check)
	} else {
		mux.HandleFunc("GET /healthz", check)
		mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			fmt.Fprint(w, `<!doctype html><html lang="ru"><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>Генератор конспектов лекций</title>
<style>body{margin:0 auto;padding:15vh 6vw;max-width:40rem;font:1.125rem/1.5 system-ui;color:#162e40}h1{line-height:1.1;font-size:clamp(2rem,6vw,3rem)}a{color:#026859}</style>
<main><h1>Генератор конспектов лекций</h1><p>Форма для отправки лекций ещё в разработке.</p><a href="/healthz">Проверить подключение к базе данных</a></main></html>`)
		})
	}
	return mux
}
