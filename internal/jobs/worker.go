package jobs

import (
	"context"
	"errors"
	"log"
	"sync"
	"time"

	"lecture-notes/internal/lecture"
)

type Queue interface {
	Claim(context.Context) ([]Job, error)
	Save(context.Context, Job, time.Time) error
}

type Pipeline interface {
	// Step продвигает одну стадию. wait означает, что SpeechKit ещё работает.
	Step(context.Context, *Job) (wait bool, err error)
	Cleanup(context.Context, Job) error
}

type Worker struct {
	Store    Queue
	Pipeline Pipeline
}

// Tick дожидается обеих задач до ответа таймеру. Одна ошибка не отменяет соседа.
func (w Worker) Tick(ctx context.Context) error {
	work, stop := context.WithTimeout(ctx, 3*time.Minute)
	defer stop()
	batch, err := w.Store.Claim(work)
	if err != nil {
		return err
	}
	var wg sync.WaitGroup
	errs := make([]error, len(batch))
	for i, j := range batch {
		wg.Go(func() {
			log.Printf("Начало задачи %s v%d %s", j.ID, j.Version, j.Stage)
			errs[i] = w.run(ctx, work, j)
			log.Printf("Конец вызова для %s v%d", j.ID, j.Version)
		})
	}
	wg.Wait()
	return errors.Join(errs...)
}

func (w Worker) run(ctx, work context.Context, j Job) error {
	deadline := j.Created.Add(lifetime)
	task, cancel := context.WithDeadline(work, deadline)
	defer cancel()

	for j.Finished == nil {
		now := time.Now().UTC()
		until, _ := task.Deadline()
		if !now.Before(deadline) {
			j.fail(now, timeoutMessage)
		} else if time.Until(until) < 15*time.Second && until.Before(deadline) {
			// Не начинаем новый вызов модели у границы времени контейнера.
			return w.Store.Save(ctx, j, now)
		} else {
			updated := j
			wait, err := w.Pipeline.Step(task, &updated)
			now = time.Now().UTC()
			switch {
			case !now.Before(deadline):
				j.fail(now, timeoutMessage)
			case err != nil:
				var service *lecture.ServiceError
				if errors.As(err, &service) {
					log.Printf("Задача %s, этап %s, сервис %s, HTTP %d", j.ID, j.Stage, service.Host, service.Code)
				} else {
					log.Printf("Задача %s, этап %s, ошибка %T", j.ID, j.Stage, err)
				}
				if (lecture.Temporary(err) || task.Err() != nil) && j.Attempt < 2 {
					j.Attempt++
					return w.deferJob(ctx, j, now.Add(time.Duration(j.Attempt)*time.Minute))
				}
				j.fail(now, reason(j.Stage, err))
			case wait:
				return w.deferJob(ctx, j, now.Add(time.Minute))
			default:
				j = updated
				j.Attempt = 0
				if j.PDF != "" {
					j.Status, j.Stage, j.Finished = Success, "cleanup", &now
				}
			}
		}
		// В частности, фиксируем ID распознавания до первого опроса операции.
		if err := w.Store.Save(ctx, j, j.Ready); err != nil {
			return err
		}
	}

	// Терминальный результат уже сохранён. Ошибка очистки его не изменит.
	cleanup, stop := context.WithTimeout(ctx, 15*time.Second)
	defer stop()
	if err := w.Pipeline.Cleanup(cleanup, j); err != nil {
		log.Printf("Повтор очистки %s после ошибки %T", j.ID, err)
		return w.Store.Save(ctx, j, time.Now().UTC().Add(time.Minute))
	}
	check := j.Finished.Add(lease)
	if !time.Now().Before(check) {
		check = time.Time{}
		j.Stage = "done"
	}
	return w.Store.Save(ctx, j, check)
}

func (w Worker) deferJob(ctx context.Context, j Job, next time.Time) error {
	if deadline := j.Created.Add(lifetime); deadline.Before(next) {
		next = deadline
	}
	return w.Store.Save(ctx, j, next)
}

func reason(stage string, err error) string {
	switch {
	case errors.Is(err, lecture.ErrLink):
		return "Некорректная ссылка на видеофайл"
	case errors.Is(err, lecture.ErrUnavailable):
		return "Файл по ссылке недоступен"
	case errors.Is(err, lecture.ErrFormat):
		return "По ссылке должен быть видеофайл MP4"
	case errors.Is(err, lecture.ErrNoSpeech):
		return "В аудиозаписи не удалось распознать речь"
	}
	var media mediaError
	if errors.As(err, &media) {
		return media.Error()
	}
	switch stage {
	case "prepare":
		return "Не удалось загрузить видео или подготовить аудиодорожку"
	case "recognize", "poll":
		return "Не удалось распознать речь"
	case "summarize":
		return "Не удалось составить конспект лекции"
	case "publish":
		return "Не удалось сформировать или сохранить PDF"
	default:
		return "Не удалось обработать лекцию"
	}
}
