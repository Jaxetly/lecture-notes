package jobs

import (
	"context"
	"errors"

	"github.com/ydb-platform/ydb-go-sdk/v3"
	"github.com/ydb-platform/ydb-go-sdk/v3/query"
)

// List читает общую историю без служебных данных распознавания и файлов.
func (s *Store) List(ctx context.Context) ([]Job, error) {
	sql := `SELECT id, Unwrap(title), Unwrap(source_url), Unwrap(created_at), Unwrap(status), Unwrap(error_ru)
 FROM ` + s.jobs + ` ORDER BY created_at DESC, id DESC;`
	rows, err := s.db.Query().QueryResultSet(ctx, sql, query.WithTxControl(query.SnapshotReadOnlyTxControl()))
	if err != nil {
		return nil, err
	}
	defer rows.Close(ctx)
	var list []Job
	for row, err := range rows.Rows(ctx) {
		if err != nil {
			return nil, err
		}
		var j Job
		if err = row.Scan(&j.ID, &j.Title, &j.URL, &j.Created, &j.Status, &j.Reason); err != nil {
			return nil, err
		}
		list = append(list, j)
	}
	return list, nil
}

// PDFKey возвращает пустую строку для отсутствующей или незавершённой задачи.
func (s *Store) PDFKey(ctx context.Context, id string) (string, error) {
	row, err := s.db.Query().QueryRow(ctx, "SELECT Unwrap(pdf_key) FROM "+s.jobs+" WHERE id=$id AND status=$success;",
		query.WithParameters(ydb.ParamsBuilder().Param("$id").Text(id).Param("$success").Text(Success).Build()),
		query.WithTxControl(query.SnapshotReadOnlyTxControl()))
	if errors.Is(err, query.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var key string
	if err = row.Scan(&key); err != nil {
		return "", err
	}
	return key, nil
}
