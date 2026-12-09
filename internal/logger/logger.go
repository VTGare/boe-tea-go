package logger

import (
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
		return zapcore.NewTee(core, newSentryCore(sentry.CaptureEvent))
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
	fields  []zapcore.Field
}

func newSentryCore(capture func(*sentry.Event) *sentry.EventID) *sentryCore {
	return &sentryCore{capture: capture}
}

func (*sentryCore) Enabled(lvl zapcore.Level) bool {
	return lvl >= zapcore.WarnLevel
}

func (c *sentryCore) With(fields []zapcore.Field) zapcore.Core {
	clone := make([]zapcore.Field, len(c.fields), len(c.fields)+len(fields))
	copy(clone, c.fields)
	clone = append(clone, fields...)

	return &sentryCore{
		capture: c.capture,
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
	for _, f := range c.fields {
		f.AddTo(enc)
		if err := extractError(f); err != nil {
			appendException(event, err)
		}
	}

	for _, f := range fields {
		f.AddTo(enc)
		if err := extractError(f); err != nil {
			appendException(event, err)
		}
	}

	if entry.Stack != "" {
		if _, exists := enc.Fields["stacktrace"]; !exists {
			enc.Fields["stacktrace"] = entry.Stack
		}
	}

	if len(enc.Fields) > 0 {
		event.Contexts = make(map[string]sentry.Context, 1)
		event.Contexts["fields"] = enc.Fields
	}

	c.capture(event)

	return nil
}

func (*sentryCore) Sync() error {
	sentry.Flush(2 * time.Second)
	return nil
}

func extractError(f zapcore.Field) error {
	if f.Type != zapcore.ErrorType || f.Interface == nil {
		return nil
	}

	err, _ := f.Interface.(error)
	return err
}

func appendException(event *sentry.Event, err error) {
	if len(event.Exception) == 0 {
		event.SetException(err, -1)
		return
	}

	tmp := sentry.NewEvent()
	tmp.SetException(err, -1)
	event.Exception = append(event.Exception, tmp.Exception...)
}
