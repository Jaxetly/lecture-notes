package lecture

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

var (
	ErrLink        = errors.New("некорректная ссылка на видеофайл")
	ErrUnavailable = errors.New("файл по ссылке недоступен")
	ErrFormat      = errors.New("по ссылке должен быть файл MP4")
)

func ValidLink(s string) bool {
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" || strings.Trim(u.Path, "/") == "" {
		return false
	}
	switch strings.ToLower(u.Hostname()) {
	case "disk.360.yandex.ru", "disk.yandex.ru", "disk.yandex.com", "disk.360.yandex.com", "yadi.sk":
		return true
	}
	return false
}

// Не передаём URL пользователя загрузчику. Адрес файла выдаёт API Диска.
func checkDownload(u *url.URL) bool {
	if u.Scheme != "https" || u.User != nil || u.Port() != "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	for _, suffix := range []string{".yandex.net", ".yandex.ru", ".yandex.com", ".yandexcloud.net"} {
		if strings.HasSuffix(host, suffix) {
			return true
		}
	}
	return false
}

func diskGet(ctx context.Context, address string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", address, nil)
	if err != nil || !checkDownload(req.URL) {
		return nil, ErrUnavailable
	}
	client := http.Client{Timeout: 150 * time.Second, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) > 6 || !checkDownload(r.URL) {
			return ErrUnavailable
		}
		return nil
	}}
	res, err := client.Do(req)
	if err != nil {
		if errors.Is(err, ErrUnavailable) {
			return nil, ErrUnavailable
		}
		return nil, &ServiceError{Host: req.URL.Hostname()}
	}
	if res.StatusCode == 200 {
		return res, nil
	}
	res.Body.Close()
	switch res.StatusCode {
	case 400:
		return nil, ErrLink
	case 403, 404, 410:
		return nil, ErrUnavailable
	default:
		return nil, &ServiceError{Host: "Яндекс Диск", Code: res.StatusCode}
	}
}

type diskFile struct {
	Type string
	File string
	Size int64
	MIME string `json:"mime_type"`
}

func (d diskFile) validate() error {
	if d.Type != "file" || d.MIME != "video/mp4" {
		return ErrFormat
	}
	if d.Size <= 0 || d.File == "" {
		return ErrUnavailable
	}
	return nil
}

type videoStream struct {
	io.ReadCloser
	size int64
}

func openVideo(ctx context.Context, link string) (*videoStream, error) {
	if !ValidLink(link) {
		return nil, ErrLink
	}
	meta, err := diskGet(ctx, "https://cloud-api.yandex.net/v1/disk/public/resources?public_key="+url.QueryEscape(link))
	if err != nil {
		return nil, err
	}
	defer meta.Body.Close()
	var d diskFile
	if json.NewDecoder(io.LimitReader(meta.Body, 1<<20)).Decode(&d) != nil {
		return nil, errors.New("ошибка чтения метаданных Яндекс Диска")
	}
	if err = d.validate(); err != nil {
		return nil, err
	}
	res, err := diskGet(ctx, d.File)
	if err != nil {
		return nil, err
	}
	if res.ContentLength >= 0 && res.ContentLength != d.Size {
		res.Body.Close()
		return nil, errors.New("размер видео не совпал с метаданными Диска")
	}
	return &videoStream{res.Body, d.Size}, nil
}

func Download(ctx context.Context, link string, w io.Writer) error {
	stream, err := openVideo(ctx, link)
	if err != nil {
		return err
	}
	defer stream.Close()
	n, err := io.Copy(w, io.LimitReader(stream, stream.size+1))
	if err != nil || n != stream.size {
		return errors.New("размер видео не совпал с метаданными Диска")
	}
	return nil
}

// UploadVideo передаёт ответ Диска в бакет потоком, не занимая /tmp контейнера.
func (c Cloud) UploadVideo(ctx context.Context, link, key string) error {
	stream, err := openVideo(ctx, link)
	if err != nil {
		return err
	}
	defer stream.Close()
	if err = c.Put(ctx, key, "video/mp4", stream); err != nil {
		return fmt.Errorf("загрузка видео: %w", err)
	}
	return nil
}

const maxAudioDuration = 4 * time.Hour

func Extract(ctx context.Context, video, audio string) (time.Duration, error) {
	// Файл может быть недоверенным. Не даём демультиплексору открывать сетевые адреса.
	args := []string{"-v", "error", "-protocol_whitelist", "file", "-f", "mov", "-select_streams", "a:0", "-show_entries", "stream=duration", "-of", "csv=p=0", video}
	out, err := exec.CommandContext(ctx, "ffprobe", args...).Output()
	if err != nil {
		return 0, errors.New("не удалось прочитать видео MP4")
	}
	if len(out) == 0 {
		return 0, errors.New("в видео нет аудиодорожки")
	}
	if seconds, _ := strconv.ParseFloat(strings.TrimSpace(string(out)), 64); seconds > maxAudioDuration.Seconds() {
		return 0, errors.New("длительность аудио превышает четыре часа")
	}
	cmd := exec.CommandContext(ctx, "ffmpeg", "-nostdin", "-v", "error", "-protocol_whitelist", "file", "-f", "mov", "-i", video, "-map", "0:a:0", "-vn", "-ac", "1", "-ar", "16000", "-c:a", "libopus", "-b:a", "32k", "-t", "14401", "-f", "ogg", "-y", audio)
	if cmd.Run() != nil {
		return 0, errors.New("не удалось извлечь аудиодорожку")
	}
	stat, err := os.Stat(audio)
	if err != nil || stat.Size() == 0 || stat.Size() > 1_000_000_000 {
		return 0, errors.New("аудиодорожка пуста или превышает 1 ГБ")
	}
	out, err = exec.CommandContext(ctx, "ffprobe", "-v", "error", "-show_entries", "format=duration", "-of", "csv=p=0", audio).Output()
	if err != nil {
		return 0, errors.New("не удалось проверить аудио")
	}
	duration, err := time.ParseDuration(strings.TrimSpace(string(out)) + "s")
	if err != nil || duration <= 0 || duration > maxAudioDuration {
		return 0, errors.New("аудиозапись должна длиться не более четырёх часов")
	}
	return duration, nil
}
