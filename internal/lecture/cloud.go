package lecture

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

type Cloud struct {
	Token, Folder, Bucket string
}

// ServiceError не содержит временный URL скачивания или тело ответа.
type ServiceError struct {
	Host string
	Code int
}

func (e *ServiceError) Error() string {
	if e.Code == 0 {
		return "нет ответа от " + e.Host
	}
	return fmt.Sprintf("%s: HTTP %d", e.Host, e.Code)
}

func Temporary(err error) bool {
	var service *ServiceError
	if errors.As(err, &service) {
		return service.Code == 0 || service.Code == 408 || service.Code == 429 || service.Code >= 500
	}
	var network net.Error
	return errors.As(err, &network) || errors.Is(err, io.ErrUnexpectedEOF)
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
	if video, ok := body.(*videoStream); ok {
		req.ContentLength = video.size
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
		return nil, &ServiceError{Host: req.URL.Host, Code: res.StatusCode}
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
		var service *ServiceError
		if errors.As(err, &service) && service.Code == 404 {
			return nil
		}
		return err
	}
	return r.Close()
}

// Keys ограничивает поиск префиксом одной задачи. Сначала собираем все
// страницы, чтобы удаление объектов не меняло состав следующей страницы.
func (c Cloud) Keys(ctx context.Context, prefix string) ([]string, error) {
	var keys []string
	q := url.Values{"list-type": {"2"}, "prefix": {prefix}}
	for {
		r, err := c.request(ctx, "GET", c.object("")+"?"+q.Encode(), "", nil)
		if err != nil {
			return nil, err
		}
		var page struct {
			Contents              []struct{ Key string }
			IsTruncated           bool
			NextContinuationToken string
		}
		err = xml.NewDecoder(r).Decode(&page)
		r.Close()
		if err != nil {
			return nil, err
		}
		for _, obj := range page.Contents {
			if !strings.HasPrefix(obj.Key, prefix) {
				return nil, errors.New("объект вне каталога задачи")
			}
			keys = append(keys, obj.Key)
		}
		if !page.IsTruncated {
			return keys, nil
		}
		if page.NextContinuationToken == "" {
			return nil, errors.New("неполный список объектов")
		}
		q.Set("continuation-token", page.NextContinuationToken)
	}
}
