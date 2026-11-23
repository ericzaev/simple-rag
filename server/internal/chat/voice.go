package chat

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"rag-assistant/server/internal/auth"
	"rag-assistant/server/internal/knowledge"
	"rag-assistant/server/internal/provider"
)

const (
	// voiceTimeout bounds one recorded question's transcription: someone is waiting for it.
	voiceTimeout = 2 * time.Minute
	// maxQuestionRunes is the question's maxLength in api/openapi.yaml.
	maxQuestionRunes = 4000
)

// ErrVoiceDisabled means the App has no speech-to-text Model, so it takes typed questions only.
var ErrVoiceDisabled = errors.New("voice input is off for this App; an Admin can turn it on in the App's settings")

// ErrTranscribeTimeout means the speech-to-text Model did not answer within voiceTimeout.
var ErrTranscribeTimeout = errors.New("the speech-to-text Model did not answer within 2 minutes")

// AudioError is a recording that cannot become a question. Code is required (empty),
// unsupported_file_type, no_speech or question_too_long.
type AudioError struct{ Code, Message string }

func (e AudioError) Error() string { return e.Message }

// Transcribe turns a question recorded for an App u can chat with into its text, with the
// App's speech-to-text Model. Nothing is stored: the caller asks the text as an ordinary
// question, so voice goes through the same pipeline as typing. The format is read from the
// bytes. Anything over the Model's limit is a provider.FileTooLargeError, whatever it holds,
// and is never sent. audio's errors are returned wrapped, so a size limit it enforces reaches
// the caller. The caller drains what is left of audio.
func (s *Service) Transcribe(ctx context.Context, u auth.User, appID uuid.UUID, audio io.Reader) (string, error) {
	app, err := s.visibleApp(ctx, u, appID)
	if err != nil {
		return "", err
	}
	if app.SpeechToTextModelID == nil {
		return "", ErrVoiceDisabled
	}
	m, target, err := s.providers.Resolve(ctx, *app.SpeechToTextModelID)
	if err != nil {
		return "", fmt.Errorf("resolving the speech-to-text model: %w", err)
	}
	f, size, err := s.spool(audio, m.Name, target.MaxFileSize)
	if err != nil {
		return "", err
	}
	defer func() { f.Close(); os.Remove(f.Name()) }()

	head := make([]byte, 12)
	n, _ := f.ReadAt(head, 0)
	name := provider.AudioName(head[:n])
	if name == "" {
		return "", AudioError{"unsupported_file_type", "the recording is not WebM, MP4/M4A, Ogg, WAV or MP3 audio"}
	}
	tctx, cancel := context.WithTimeout(ctx, voiceTimeout)
	defer cancel()
	text, err := provider.Transcribe(tctx, target, name, f, size)
	if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
		return "", ErrTranscribeTimeout
	}
	if err != nil {
		return "", err
	}
	text = strings.TrimSpace(text)
	switch {
	case text == "":
		return "", AudioError{"no_speech", fmt.Sprintf("%s recognized no speech in the recording", m.Name)}
	case utf8.RuneCountInString(text) > maxQuestionRunes:
		return "", AudioError{"question_too_long", fmt.Sprintf("the recording's text is over the %d characters a question may have; ask a shorter question", maxQuestionRunes)}
	}
	return text, nil
}

// spool copies audio to a file under the files volume, since Transcribe needs the size before
// it sends, and returns it rewound with its size. It reads one byte past limit (0: none) at
// most, enough to know it is over: that is a provider.FileTooLargeError for model. An empty
// recording is an AudioError. On success the caller closes and removes the file.
func (s *Service) spool(audio io.Reader, model string, limit int64) (_ *os.File, size int64, err error) {
	if err := os.MkdirAll(s.spoolDir, 0o750); err != nil {
		return nil, 0, fmt.Errorf("spooling the recording: %w", err)
	}
	f, err := os.CreateTemp(s.spoolDir, "voice-*")
	if err != nil {
		return nil, 0, fmt.Errorf("spooling the recording: %w", err)
	}
	defer func() {
		if err != nil {
			f.Close()
			os.Remove(f.Name())
		}
	}()
	r := audio
	if limit > 0 {
		r = io.LimitReader(audio, limit+1)
	}
	br := &bodyReader{r: r}
	if size, err = io.Copy(f, br); err != nil {
		if br.err != nil { // the client side: a cut-off body, or the upload limit
			return nil, 0, fmt.Errorf("%w: %w", knowledge.ErrUploadInterrupted, br.err)
		}
		return nil, 0, fmt.Errorf("spooling the recording: %w", err)
	}
	switch {
	case limit > 0 && size > limit:
		return nil, 0, provider.FileTooLargeError{Model: model, Limit: limit}
	case size == 0:
		return nil, 0, AudioError{"required", "the recording is empty"}
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, 0, fmt.Errorf("rewinding the recording: %w", err)
	}
	return f, size, nil
}

// bodyReader remembers a read failure, to tell the client's failures from the disk's.
type bodyReader struct {
	r   io.Reader
	err error
}

func (b *bodyReader) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	if err != nil && err != io.EOF {
		b.err = err
	}
	return n, err
}

// removeSpooled deletes recordings left in dir by a crash: a spooled file never outlives its request.
func removeSpooled(dir string) error {
	names, err := filepath.Glob(filepath.Join(dir, "voice-*"))
	if err != nil {
		return err
	}
	for _, n := range names {
		if err := os.Remove(n); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}
