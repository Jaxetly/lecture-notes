// Package jobs хранит состояние задач и расписание работы в одной базе YDB.
package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/ydb-platform/ydb-go-sdk/v3"
	"github.com/ydb-platform/ydb-go-sdk/v3/query"
)

const (
	Queued  = "В очереди"
	Running = "В обработке"
	Success = "Успешно завершено"
	Failed  = "Ошибка"

	lease    = 5 * time.Minute
	lifetime = 13 * time.Minute
)

var (
	ErrEmpty = errors.New("заполните название лекции и ссылку на видео")
	ErrLost  = errors.New("задача уже передана другому обработчику")
)

type Job struct {
	ID, Title, URL         string
	Created, Ready         time.Time
	Finished               *time.Time
	Status, Stage          string
	Version                uint64
	Attempt                uint32
	Operation, PDF, Reason string
	Files                  struct {
		Audio, Text, Summary string
	}
}

type Store struct {
	db          *ydb.Driver
	jobs, queue string
}

func NewStore(db *ydb.Driver, prefix string) (*Store, error) {
	if !regexp.MustCompile("^[a-z][a-z0-9-]{0,20}[a-z0-9]$").MatchString(prefix) {
		return nil, errors.New("некорректный префикс таблиц")
	}
	return &Store{db: db, jobs: "`" + prefix + "-jobs`", queue: "`" + prefix + "-queue`"}, nil
}

func (s *Store) Health(ctx context.Context) error {
	row, err := s.db.Query().QueryRow(ctx, "SELECT COUNT(*) FROM (SELECT id FROM "+s.jobs+" LIMIT 1);", query.WithTxControl(query.SnapshotReadOnlyTxControl()))
	if err != nil {
		return err
	}
	var n uint64
	return row.Scan(&n)
}

func (s *Store) transaction(ctx context.Context, fn query.TxOperation) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return s.db.Query().DoTx(ctx, fn, query.WithTxSettings(query.TxSettings(query.WithSerializableReadWrite())))
}

// Create проверяет только заполнение полей. Даже недействительная ссылка попадает в историю.
func (s *Store) Create(ctx context.Context, title, link string) (Job, error) {
	title, link = strings.TrimSpace(title), strings.TrimSpace(link)
	if title == "" || link == "" {
		return Job{}, ErrEmpty
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	j := Job{ID: uuid.NewString(), Title: title, URL: link, Created: now, Ready: now, Status: Queued, Stage: "prepare"}
	err := s.transaction(ctx, func(ctx context.Context, tx query.TxActor) error {
		return s.write(ctx, tx, j, time.Time{})
	})
	return j, err
}

// write вызывается внутри транзакции. Нулевой old означает создание,
// нулевой Ready — окончательное снятие с очереди с сохранением истории.
func (s *Store) write(ctx context.Context, tx query.TxActor, j Job, old time.Time) error {
	files, err := json.Marshal(j.Files)
	if err != nil {
		return err
	}
	params := ydb.ParamsBuilder().
		Param("$id").Text(j.ID).Param("$title").Text(j.Title).Param("$url").Text(j.URL).
		Param("$created").Timestamp(j.Created).Param("$status").Text(j.Status).Param("$stage").Text(j.Stage).
		Param("$version").Uint64(j.Version).Param("$attempt").Uint32(j.Attempt).
		Param("$op").Text(j.Operation).Param("$files").JSONFromBytes(files).
		Param("$pdf").Text(j.PDF).Param("$reason").Text(j.Reason).
		Param("$finished").BeginOptional().Timestamp(j.Finished).EndOptional()
	var ready *time.Time
	if !j.Ready.IsZero() {
		ready = &j.Ready
	}
	params = params.Param("$ready").BeginOptional().Timestamp(ready).EndOptional()
	action := "UPSERT"
	if old.IsZero() {
		action = "INSERT"
	}
	sql := action + " INTO " + s.jobs + ` (id,title,source_url,created_at,status,stage,version,attempt,operation_id,intermediate_keys,pdf_key,error_ru,finished_at,ready_at)
 VALUES ($id,$title,$url,$created,$status,$stage,$version,$attempt,$op,$files,$pdf,$reason,$finished,$ready);`
	if !old.Equal(j.Ready) {
		if !old.IsZero() {
			params = params.Param("$old").Timestamp(old)
			sql += " DELETE FROM " + s.queue + " WHERE ready_at=$old AND job_id=$id;"
		}
		if ready != nil {
			sql += " INSERT INTO " + s.queue + " (ready_at,job_id) VALUES (Unwrap($ready),$id);"
		}
	}
	return tx.Exec(ctx, sql, query.WithParameters(params.Build()))
}

// Claim переносит первые две доступные записи на конец аренды. Внешние
// вызовы начинаются только после успешного подтверждения всей транзакции.
func (s *Store) Claim(ctx context.Context) ([]Job, error) {
	sql := `SELECT j.id, Unwrap(j.title), Unwrap(j.source_url), Unwrap(j.created_at), q.ready_at,
 j.finished_at, Unwrap(j.status), Unwrap(j.stage), Unwrap(j.version), Unwrap(j.attempt),
 Unwrap(j.operation_id), Unwrap(j.intermediate_keys), Unwrap(j.pdf_key), Unwrap(j.error_ru)
 FROM (SELECT ready_at, job_id FROM ` + s.queue + ` WHERE ready_at <= $now ORDER BY ready_at, job_id LIMIT 2) AS q
 INNER JOIN ` + s.jobs + ` AS j ON j.id=q.job_id AND j.ready_at=q.ready_at;`
	var batch []Job
	err := s.transaction(ctx, func(ctx context.Context, tx query.TxActor) error {
		batch = nil
		now := time.Now().UTC().Truncate(time.Microsecond)
		rows, err := tx.QueryResultSet(ctx, sql, query.WithParameters(ydb.ParamsBuilder().Param("$now").Timestamp(now).Build()))
		if err != nil {
			return err
		}
		defer rows.Close(ctx)
		for row, err := range rows.Rows(ctx) {
			if err != nil {
				return err
			}
			var j Job
			var raw string
			if err = row.Scan(&j.ID, &j.Title, &j.URL, &j.Created, &j.Ready, &j.Finished, &j.Status, &j.Stage, &j.Version, &j.Attempt, &j.Operation, &raw, &j.PDF, &j.Reason); err != nil {
				return err
			}
			if err = json.Unmarshal([]byte(raw), &j.Files); err != nil {
				return err
			}
			batch = append(batch, j)
		}
		for i := range batch {
			j := &batch[i]
			old := j.Ready
			j.Version++
			j.Ready = now.Add(lease)
			if j.Finished == nil {
				j.Status = Running
				// В назначенный срок можно отозвать даже ещё не истёкшую аренду.
				deadline := j.Created.Add(lifetime)
				if !now.Before(deadline) {
					j.fail(now, timeoutMessage)
				} else if deadline.Before(j.Ready) {
					j.Ready = deadline
				}
			}
			if err = s.write(ctx, tx, *j, old); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return batch, nil
}

// Save сохраняет промежуточный результат или меняет время следующего запуска.
// Проверка владения и перенос строки очереди неделимы.
func (s *Store) Save(ctx context.Context, j Job, next time.Time) error {
	return s.transaction(ctx, func(ctx context.Context, tx query.TxActor) error {
		row, err := tx.QueryRow(ctx, "SELECT COUNT(*) FROM "+s.jobs+" WHERE id=$id AND version=$version AND ready_at=$old;",
			query.WithParameters(ydb.ParamsBuilder().Param("$id").Text(j.ID).Param("$version").Uint64(j.Version).Param("$old").Timestamp(j.Ready).Build()))
		if err != nil {
			return err
		}
		var n uint64
		if err = row.Scan(&n); err != nil {
			return err
		}
		if n != 1 {
			return ErrLost
		}
		old := j.Ready
		updated := j
		updated.Ready = next
		return s.write(ctx, tx, updated, old)
	})
}

const timeoutMessage = "Превышено время обработки лекции"

func (j *Job) fail(now time.Time, reason string) {
	j.Status, j.Stage, j.Reason, j.PDF, j.Finished = Failed, "cleanup", reason, "", &now
}
