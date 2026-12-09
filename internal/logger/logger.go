package logger

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"time"

	"github.com/getsentry/sentry-go"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

func Sentry(dsn string) (zap.Option, error) {
	err := sentry.Init(sentry.ClientOptions{
		Dsn: dsn,
	})
	if err != nil {
		return nil, err
	}

	return zap.WrapCore(func(core zapcore.Core) zapcore.Core {
		return zapcore.NewTee(core, newSentryCore(sentry.CaptureEvent, sentry.Flush))
	}), nil
}

func SentryLevel(zapLevel zapcore.Level) sentry.Level {
	switch zapLevel {
	case zapcore.WarnLevel:
		return sentry.LevelWarning
	case zapcore.ErrorLevel:
		return sentry.LevelError
	case zapcore.DPanicLevel, zapcore.PanicLevel, zapcore.FatalLevel:
		return sentry.LevelFatal
	default:
		return sentry.LevelInfo
	}
}

type sentryCore struct {
	capture func(*sentry.Event) *sentry.EventID
	flush   func(time.Duration) bool
	fields  []zapcore.Field
}

func newSentryCore(capture func(*sentry.Event) *sentry.EventID, flush func(time.Duration) bool) *sentryCore {
	return &sentryCore{
		capture: capture,
		flush:   flush,
	}
}

func (*sentryCore) Enabled(lvl zapcore.Level) bool {
	return lvl >= zapcore.ErrorLevel
}

func (c *sentryCore) With(fields []zapcore.Field) zapcore.Core {
	clone := make([]zapcore.Field, len(c.fields), len(c.fields)+len(fields))
	copy(clone, c.fields)
	clone = append(clone, fields...)

	return &sentryCore{
		capture: c.capture,
		flush:   c.flush,
		fields:  clone,
	}
}

func (c *sentryCore) Check(entry zapcore.Entry, checked *zapcore.CheckedEntry) *zapcore.CheckedEntry {
	if c.Enabled(entry.Level) {
		return checked.AddCore(entry, c)
	}

	return checked
}

func (c *sentryCore) Write(entry zapcore.Entry, fields []zapcore.Field) error {
	event := &sentry.Event{
		Timestamp: entry.Time,
		Logger:    entry.LoggerName,
		Message:   entry.Message,
		Level:     SentryLevel(entry.Level),
	}

	enc := zapcore.NewMapObjectEncoder()
	var errs []error

	for _, f := range c.fields {
		f.AddTo(enc)
		if err := extractError(f); err != nil {
			errs = append(errs, err)
		}
	}

	for _, f := range fields {
		f.AddTo(enc)
		if err := extractError(f); err != nil {
			errs = append(errs, err)
		}
	}

	if len(errs) == 1 {
		event.SetException(errs[0], -1)
	} else if len(errs) > 1 {
		event.SetException(errors.Join(errs...), -1)
	}

	if entry.Stack != "" {
		if _, exists := enc.Fields["stacktrace"]; !exists {
			enc.Fields["stacktrace"] = entry.Stack
		}
	}

	sanitizeFields(enc.Fields)

	if panicVal, ok := enc.Fields["panic"]; ok {
		cmd := ""
		if v, hasCmd := enc.Fields["command"]; hasCmd {
			cmd = fmt.Sprint(v)
		}

		event.Fingerprint = []string{"panic", cmd, fmt.Sprint(panicVal)}
	}

	if len(enc.Fields) > 0 {
		event.Contexts = make(map[string]sentry.Context, 1)
		event.Contexts["fields"] = enc.Fields
	}

	c.capture(event)

	if entry.Level >= zapcore.DPanicLevel && c.flush != nil {
		c.flush(2 * time.Second)
	}

	return nil
}

func (c *sentryCore) Sync() error {
	if c.flush != nil {
		c.flush(2 * time.Second)
	}

	return nil
}

func extractError(f zapcore.Field) error {
	if f.Type != zapcore.ErrorType || f.Interface == nil {
		return nil
	}

	err, ok := f.Interface.(error)
	if !ok || isNilError(err) {
		return nil
	}

	return err
}

func isNilError(err error) bool {
	if err == nil {
		return true
	}

	rv := reflect.ValueOf(err)
	switch rv.Kind() {
	case reflect.Ptr, reflect.Interface, reflect.Slice, reflect.Map, reflect.Func, reflect.Chan:
		return rv.IsNil()
	default:
		return false
	}
}

// sanitizeFields replaces values that encoding/json cannot marshal so
// sentry-go does not drop the entire event.
func sanitizeFields(fields map[string]any) {
	for k, v := range fields {
		if _, err := json.Marshal(v); err != nil {
			fields[k] = fmt.Sprint(v)
		}
	}
}
