package jobs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"lecture-notes/internal/lecture"
)

type CloudPipeline struct {
	Cloud    lecture.Cloud
	VideoDir string
}

// Текст ошибки Extract задаётся приложением. stderr FFmpeg в него не входит.
type mediaError struct{ error }

func (p CloudPipeline) prepare(ctx context.Context, j *Job, prefix string) error {
	key := prefix + "video.mp4"
	if err := p.Cloud.UploadVideo(ctx, j.URL, key); err != nil {
		return err
	}
	// В контейнер смонтирован только префикс tmp/ бакета.
	video := filepath.Join(p.VideoDir, strings.TrimPrefix(key, "tmp/"))
	dir, err := os.MkdirTemp("", "lecture-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	audio := filepath.Join(dir, "audio.ogg")
	if _, err = lecture.Extract(ctx, video, audio); err != nil {
		return mediaError{err}
	}
	f, err := os.Open(audio)
	if err != nil {
		return err
	}
	defer f.Close()
	j.Files.Audio = prefix + "audio.ogg"
	return p.Cloud.Put(ctx, j.Files.Audio, "audio/ogg", f)
}

func (p CloudPipeline) Step(ctx context.Context, j *Job) (bool, error) {
	c := p.Cloud
	prefix := fmt.Sprintf("tmp/%s/%d/", j.ID, j.Version)
	switch j.Stage {
	case "prepare":
		if err := p.prepare(ctx, j, prefix); err != nil {
			return false, err
		}
		j.Stage = "recognize"
	case "recognize":
		op, err := c.Recognize(ctx, j.Files.Audio)
		if err != nil {
			return false, err
		}
		j.Operation, j.Stage = op, "poll"
	case "poll":
		ready, err := c.Ready(ctx, j.Operation)
		if err != nil {
			return false, err
		}
		if !ready {
			return true, nil
		}
		text, err := c.Transcript(ctx, j.Operation)
		if err != nil {
			return false, err
		}
		j.Files.Text = prefix + "text.txt"
		if err = c.Put(ctx, j.Files.Text, "text/plain; charset=utf-8", strings.NewReader(text)); err != nil {
			return false, err
		}
		j.Stage = "summarize"
	case "summarize":
		text, err := c.Get(ctx, j.Files.Text)
		if err != nil {
			return false, err
		}
		summary, _, err := c.Summarize(ctx, string(text))
		if err != nil {
			return false, err
		}
		j.Files.Summary = prefix + "summary.txt"
		if err = c.Put(ctx, j.Files.Summary, "text/plain; charset=utf-8", strings.NewReader(summary)); err != nil {
			return false, err
		}
		j.Stage = "publish"
	case "publish":
		text, err := c.Get(ctx, j.Files.Summary)
		if err != nil {
			return false, err
		}
		pdf, err := lecture.PDF(j.Title, string(text))
		if err != nil {
			return false, err
		}
		key := fmt.Sprintf("pdf/%s/%d.pdf", j.ID, j.Version)
		if err = c.Put(ctx, key, "application/pdf", bytes.NewReader(pdf)); err != nil {
			return false, err
		}
		j.PDF = key
	default:
		return false, errors.New("неизвестный этап задачи")
	}
	return false, nil
}

func (p CloudPipeline) Cleanup(ctx context.Context, j Job) error {
	if j.Finished == nil || j.ID == "" || strings.ContainsAny(j.ID, "/.?#") {
		return errors.New("некорректная задача для очистки")
	}
	for _, root := range []string{"tmp/", "pdf/"} {
		keys, err := p.Cloud.Keys(ctx, root+j.ID+"/")
		if err != nil {
			return err
		}
		for _, key := range keys {
			if key == j.PDF {
				continue
			}
			if err = p.Cloud.Delete(ctx, key); err != nil {
				return err
			}
		}
	}
	return nil
}
