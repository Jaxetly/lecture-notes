// Команда lecture обрабатывает одну запись с Яндекс Диска.
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"lecture-notes/internal/lecture"
)

func main() {
	log.SetFlags(log.Ltime)
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() (result error) {
	link := flag.String("url", "", "публичная ссылка на MP4 с Яндекс Диска")
	title := flag.String("title", "", "название лекции")
	previous := flag.String("operation", "", "использовать ранее полученный ID операции SpeechKit")
	out := flag.String("out", "output/pdf/lecture.pdf", "куда скачать результат")
	flag.Parse()
	if strings.TrimSpace(*title) == "" || (*link == "") == (*previous == "") {
		return errors.New("укажите -title и один из -url или -operation")
	}
	c := lecture.Cloud{Token: os.Getenv("YC_TOKEN"), Folder: os.Getenv("FOLDER_ID"), Bucket: os.Getenv("BUCKET")}
	os.Unsetenv("YC_TOKEN")
	if c.Token == "" || c.Folder == "" || c.Bucket == "" {
		return errors.New("задайте YC_TOKEN сервисного аккаунта, FOLDER_ID и BUCKET")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 13*time.Minute)
	defer cancel()
	id := rand.Text()
	prefix := "tmp/" + id + "/1/"
	log.Printf("Задача %s", id)
	defer func() {
		// Истечение срока обработки не должно отменять удаление промежуточных файлов.
		cleanupCtx, stop := context.WithTimeout(context.Background(), time.Minute)
		defer stop()
		result = errors.Join(result, cleanup(cleanupCtx, c, prefix))
	}()
	op := *previous
	if op == "" {
		if err := prepare(ctx, c, prefix, *link); err != nil {
			return err
		}
		var err error
		op, err = c.Recognize(ctx, prefix+"audio.ogg")
		if err != nil {
			return err
		}
		log.Printf("Операция SpeechKit %s", op)
	}
	for {
		ready, err := c.Ready(ctx, op)
		if err != nil {
			return err
		}
		if ready {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(8 * time.Second):
		}
	}
	transcript, err := c.Transcript(ctx, op)
	if err != nil {
		return err
	}
	if err = c.Put(ctx, prefix+"text.txt", "text/plain; charset=utf-8", strings.NewReader(transcript)); err != nil {
		return err
	}
	log.Printf("SpeechKit распознал %d слов", len(strings.Fields(transcript)))
	return finish(ctx, c, id, *title, transcript, *out)
}

func prepare(ctx context.Context, c lecture.Cloud, prefix, link string) error {
	dir, err := os.MkdirTemp("", "lecture-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	video := filepath.Join(dir, "video.mp4")
	audio := filepath.Join(dir, "audio.ogg")
	f, err := os.Create(video)
	if err != nil {
		return err
	}
	err = lecture.Download(ctx, link, f)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	duration, err := lecture.Extract(ctx, video, audio)
	if err != nil {
		return err
	}
	log.Printf("Аудио Ogg Opus, моно, %s", duration.Round(time.Second))
	for _, item := range []struct{ path, mime string }{{video, "video/mp4"}, {audio, "audio/ogg"}} {
		src, err := os.Open(item.path)
		if err != nil {
			return err
		}
		if err = c.Put(ctx, prefix+filepath.Base(item.path), item.mime, src); err != nil {
			return fmt.Errorf("загрузка %s: %w", item.mime, err)
		}
	}
	return nil
}

func finish(ctx context.Context, c lecture.Cloud, id, title, transcript, out string) error {
	prefix := "tmp/" + id + "/1/"
	summary, usage, err := c.Summarize(ctx, transcript)
	if err != nil {
		return fmt.Errorf("конспект: %w", err)
	}
	log.Printf("Конспект содержит %d слов, входных токенов %d, выходных %d", len(strings.Fields(summary)), usage.Input, usage.Output)
	if err = c.Put(ctx, prefix+"summary.txt", "text/plain; charset=utf-8", strings.NewReader(summary)); err != nil {
		return err
	}
	pdf, err := lecture.PDF(title, summary)
	if err != nil {
		return err
	}
	key := "pdf/" + id + "/1.pdf"
	if err = c.Put(ctx, key, "application/pdf", bytes.NewReader(pdf)); err != nil {
		return err
	}
	data, err := c.Get(ctx, key)
	if err != nil {
		return err
	}
	if !bytes.Equal(pdf, data) {
		return errors.New("содержимое загруженного PDF изменилось")
	}
	if err = os.MkdirAll(filepath.Dir(out), 0700); err != nil {
		return err
	}
	if err = os.WriteFile(out, data, 0600); err != nil {
		return err
	}
	log.Printf("Получен %s (%d байт) из %s", out, len(data), key)
	return nil
}

func cleanup(ctx context.Context, c lecture.Cloud, prefix string) error {
	var problems []error
	for _, file := range []string{"video.mp4", "audio.ogg", "text.txt", "summary.txt"} {
		if err := c.Delete(ctx, prefix+file); err != nil {
			problems = append(problems, fmt.Errorf("очистка %s: %w", file, err))
		}
	}
	return errors.Join(problems...)
}
