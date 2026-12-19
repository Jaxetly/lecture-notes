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
	"regexp"
	"time"

	"github.com/ydb-platform/ydb-go-sdk/v3"
	"github.com/ydb-platform/ydb-go-sdk/v3/query"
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
	if !regexp.MustCompile("^[a-z][a-z0-9-]{0,20}[a-z0-9]$").MatchString(prefix) {
		return errors.New("некорректный префикс таблиц")
	}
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
	db, err := ydb.Open(ctx, os.Getenv("YDB_ENDPOINT"), yc.WithInternalCA(), yc.WithCredentials())
	if err != nil {
		return errors.New("не удалось открыть YDB")
	}
	defer db.Close(context.Background())
	s := &http.Server{
		Addr: ":" + os.Getenv("PORT"), ReadHeaderTimeout: 5 * time.Second,
		Handler: routes(mode, func(ctx context.Context) (uint64, error) {
			return available(ctx, db, prefix, mode)
		}),
	}
	return s.ListenAndServe()
}

// Для проверки доступа читаем максимум две строки. Владение задачами не меняется.
func available(ctx context.Context, db *ydb.Driver, prefix, mode string) (uint64, error) {
	sql := "SELECT COUNT(*) FROM (SELECT id FROM `" + prefix + "-jobs` LIMIT 1);"
	if mode == "worker" {
		sql = "SELECT COUNT(*) FROM (SELECT job_id FROM `" + prefix + "-queue` WHERE ready_at <= CurrentUtcTimestamp() LIMIT 2);"
	}
	row, err := db.Query().QueryRow(ctx, sql, query.WithTxControl(query.SnapshotReadOnlyTxControl()))
	if err != nil {
		return 0, err
	}
	var count uint64
	if err = row.Scan(&count); err != nil {
		return 0, err
	}
	return count, nil
}

type probe func(context.Context) (uint64, error)

func routes(mode string, read probe) http.Handler {
	mux := http.NewServeMux()
	check := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		count, err := read(ctx)
		if err != nil {
			log.Printf("YDB: %T, transport=%t, timeout=%t", err, ydb.IsTransportError(err), errors.Is(err, context.DeadlineExceeded))
			http.Error(w, "База данных временно недоступна", http.StatusServiceUnavailable)
			return
		}
		if mode == "worker" {
			log.Printf("Очередь проверена, доступно задач в выборке: %d", count)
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
