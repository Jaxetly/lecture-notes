package lecture

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"
)

type Cloud struct {
	Token, Folder, Bucket string
}

func (c Cloud) object(key string) string {
	return "https://storage.yandexcloud.net/" + c.Bucket + "/" + key
}

// Запросы к облаку не должны пересылать заголовок авторизации по редиректам.
var client = http.Client{Timeout: 150 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (c Cloud) request(ctx context.Context, method, address, mime string, body io.Reader) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, method, address, body)
	if err != nil {
		return nil, errors.New("некорректный адрес сервиса")
	}
	if f, ok := body.(*os.File); ok {
		stat, err := f.Stat()
		if err != nil {
			return nil, err
		}
		req.ContentLength = stat.Size()
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	if mime != "" {
		req.Header.Set("Content-Type", mime)
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("нет ответа от %s: %w", req.URL.Host, err)
	}
	if res.StatusCode/100 != 2 {
		defer res.Body.Close()
		return nil, fmt.Errorf("%s %s: HTTP %d", req.Method, req.URL.Host, res.StatusCode)
	}
	return res.Body, nil
}

func (c Cloud) json(ctx context.Context, address string, input, output any) error {
	method := "GET"
	var body io.Reader
	if input != nil {
		data, err := json.Marshal(input)
		if err != nil {
			return err
		}
		body = bytes.NewReader(data)
		method = "POST"
	}
	r, err := c.request(ctx, method, address, "application/json", body)
	if err != nil {
		return err
	}
	defer r.Close()
	return json.NewDecoder(r).Decode(output)
}

func (c Cloud) Put(ctx context.Context, key, mime string, body io.Reader) error {
	r, err := c.request(ctx, "PUT", c.object(key), mime, body)
	if err != nil {
		return err
	}
	return r.Close()
}
func (c Cloud) Get(ctx context.Context, key string) ([]byte, error) {
	r, err := c.request(ctx, "GET", c.object(key), "", nil)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return io.ReadAll(io.LimitReader(r, 16<<20))
}
func (c Cloud) Delete(ctx context.Context, key string) error {
	r, err := c.request(ctx, "DELETE", c.object(key), "", nil)
	if err != nil {
		return err
	}
	return r.Close()
}
