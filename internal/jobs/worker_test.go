package jobs

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"lecture-notes/internal/lecture"
)

type memoryQueue struct {
	jobs  []Job
	mu    sync.Mutex
	saved []Job
	fail  error
}

func (q *memoryQueue) Claim(context.Context) ([]Job, error) { return q.jobs, nil }
func (q *memoryQueue) Save(_ context.Context, j Job, next time.Time) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.fail != nil {
		return q.fail
	}
	j.Ready = next
	q.saved = append(q.saved, j)
	return nil
}

type steps struct {
	step    func(context.Context, *Job) (bool, error)
	cleanup func(Job) error
}

func (p steps) Step(ctx context.Context, j *Job) (bool, error) { return p.step(ctx, j) }
func (p steps) Cleanup(_ context.Context, j Job) error {
	if p.cleanup != nil {
		return p.cleanup(j)
	}
	return nil
}

func running(id, stage string) Job {
	now := time.Now().UTC()
	return Job{ID: id, Stage: stage, Status: Running, Created: now, Ready: now.Add(lease), Version: 1}
}

func TestTwoJobsOverlap(t *testing.T) {
	q := &memoryQueue{jobs: []Job{running("one", "publish"), running("two", "publish")}}
	started := make(chan string, 2)
	release := make(chan struct{})
	p := steps{step: func(ctx context.Context, j *Job) (bool, error) {
		started <- j.ID
		select {
		case <-release:
			j.PDF = "pdf/" + j.ID + "/1.pdf"
			return false, nil
		case <-ctx.Done():
			return false, ctx.Err()
		}
	}}
	done := make(chan error, 1)
	go func() { done <- (Worker{q, p}).Tick(t.Context()) }()
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	ids := map[string]bool{}
	for range 2 {
		select {
		case id := <-started:
			ids[id] = true
		case <-time.After(2 * time.Second):
			t.Fatal("обработчики не запустились параллельно")
		}
	}
	if !ids["one"] || !ids["two"] {
		t.Fatal(ids)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if len(q.saved) != 4 {
		t.Fatalf("записей %d", len(q.saved))
	}
	for _, j := range q.saved {
		if j.Status != Success || j.PDF != "pdf/"+j.ID+"/1.pdf" || j.Finished == nil {
			t.Fatal(j)
		}
	}
}

func TestWaitKeepsOperation(t *testing.T) {
	j := running("one", "recognize")
	q := &memoryQueue{jobs: []Job{j}}
	submitted := 0
	p := steps{step: func(_ context.Context, j *Job) (bool, error) {
		switch j.Stage {
		case "recognize":
			submitted++
			j.Operation = "op"
			j.Stage = "poll"
			return false, nil
		case "poll":
			if len(q.saved) == 0 || q.saved[0].Operation != "op" || j.Operation != "op" {
				t.Error("ID не сохранён")
			}
			return true, nil
		}
		return false, errors.New("неожиданная стадия")
	}}
	for i := 0; i < 2; i++ {
		if err := (Worker{q, p}).Tick(t.Context()); err != nil {
			t.Fatal(err)
		}
		last := q.saved[len(q.saved)-1]
		if last.Stage != "poll" || last.Attempt != 0 || last.Status != Running || last.Ready.Before(j.Created.Add(time.Minute)) {
			t.Fatal(last)
		}
		q.jobs = []Job{last}
	}
	if submitted != 1 {
		t.Fatal(submitted)
	}
}

func TestRetriesAndTimeout(t *testing.T) {
	for _, tc := range []struct {
		name    string
		err     error
		attempt uint32
		expired bool
		want    string
	}{
		{"rate limit", &lecture.ServiceError{Code: 429}, 0, false, ""},
		{"server error", &lecture.ServiceError{Code: 503}, 1, false, ""},
		{"exhausted", &lecture.ServiceError{Code: 503}, 2, false, "Не удалось загрузить видео или подготовить аудиодорожку"},
		{"unavailable", lecture.ErrUnavailable, 0, false, "Файл по ссылке недоступен"},
		{"format", lecture.ErrFormat, 0, false, "По ссылке должен быть видеофайл MP4"},
		{"private", errors.New("internal data"), 0, false, "Не удалось загрузить видео или подготовить аудиодорожку"},
		{"expired", nil, 0, true, timeoutMessage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			j := running("x", "prepare")
			j.Attempt = tc.attempt
			if tc.expired {
				j.Created = j.Created.Add(-lifetime)
			}
			q := &memoryQueue{jobs: []Job{j}}
			p := steps{step: func(_ context.Context, j *Job) (bool, error) {
				if tc.expired {
					t.Error("истекшую задачу запустили")
				}
				return false, tc.err
			}}
			if err := (Worker{q, p}).Tick(t.Context()); err != nil {
				t.Fatal(err)
			}
			got := q.saved[len(q.saved)-1]
			if got.Reason != tc.want {
				t.Fatal(got)
			}
			if tc.want != "" {
				if got.Status != Failed || got.Finished == nil || got.Stage != "cleanup" {
					t.Fatal(got)
				}
			} else if got.Attempt != j.Attempt+1 || got.Status != Running || got.Ready.Before(j.Created.Add(time.Duration(got.Attempt)*time.Minute)) {
				t.Fatal(got)
			}
		})
	}
}

func TestCleanupRetryKeepsResult(t *testing.T) {
	j := running("x", "cleanup")
	finish := time.Now().UTC().Add(-lease)
	j.Finished = &finish
	j.Status = Success
	j.PDF = "pdf/x/1.pdf"
	q := &memoryQueue{jobs: []Job{j}}
	calls := 0
	p := steps{cleanup: func(got Job) error {
		calls++
		if calls == 1 {
			return errors.New("storage unavailable")
		}
		return nil
	}}
	for range 2 {
		if err := (Worker{q, p}).Tick(t.Context()); err != nil {
			t.Fatal(err)
		}
		q.jobs = []Job{q.saved[len(q.saved)-1]}
	}
	if calls != 2 || q.saved[0].Ready.IsZero() || !q.saved[1].Ready.IsZero() || q.saved[1].Stage != "done" {
		t.Fatal(q.saved)
	}
	for _, got := range q.saved {
		if got.PDF != j.PDF || got.Status != Success || got.Finished != j.Finished {
			t.Fatal(got)
		}
	}
}

func TestLostLeaseStopsBeforeCleanup(t *testing.T) {
	q := &memoryQueue{jobs: []Job{running("x", "publish")}, fail: ErrLost}
	p := steps{step: func(_ context.Context, j *Job) (bool, error) { j.PDF = "unconfirmed"; return false, nil },
		cleanup: func(Job) error { t.Error("очистка без подтверждения"); return nil }}
	if err := (Worker{q, p}).Tick(t.Context()); !errors.Is(err, ErrLost) {
		t.Fatal(err)
	}
}

func TestEmptyForm(t *testing.T) {
	for _, input := range [][2]string{{"   ", "url"}, {"name", "\n"}} {
		if _, err := (&Store{}).Create(t.Context(), input[0], input[1]); !errors.Is(err, ErrEmpty) {
			t.Fatal(err)
		}
	}
}
