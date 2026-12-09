package logger

import (
	"errors"
	"testing"

	"github.com/getsentry/sentry-go"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

func TestLogger(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Logger Suite")
}

var _ = Describe("sentryCore", func() {
	var (
		captured []*sentry.Event
		log      *zap.Logger
	)

	BeforeEach(func() {
		captured = nil
		core := newSentryCore(func(event *sentry.Event) *sentry.EventID {
			captured = append(captured, event)
			return nil
		})
		log = zap.New(core)
	})

	It("ignores debug and info and captures warn, error, and dpanic with matching levels", func() {
		log.Debug("debug message")
		log.Info("info message")
		log.Warn("warn message")
		log.Error("error message")
		log.DPanic("dpanic message")

		Expect(captured).To(HaveLen(3))

		Expect(captured[0].Level).To(Equal(sentry.LevelWarning))
		Expect(captured[0].Message).To(Equal("warn message"))
		Expect(captured[0].Contexts).To(BeEmpty())

		Expect(captured[1].Level).To(Equal(sentry.LevelError))
		Expect(captured[1].Message).To(Equal("error message"))

		Expect(captured[2].Level).To(Equal(sentry.LevelFatal))
		Expect(captured[2].Message).To(Equal("dpanic message"))
	})

	It("maps all zap levels to Sentry levels", func() {
		Expect(SentryLevel(zapcore.DebugLevel)).To(Equal(sentry.LevelInfo))
		Expect(SentryLevel(zapcore.InfoLevel)).To(Equal(sentry.LevelInfo))
		Expect(SentryLevel(zapcore.WarnLevel)).To(Equal(sentry.LevelWarning))
		Expect(SentryLevel(zapcore.ErrorLevel)).To(Equal(sentry.LevelError))
		Expect(SentryLevel(zapcore.DPanicLevel)).To(Equal(sentry.LevelFatal))
		Expect(SentryLevel(zapcore.PanicLevel)).To(Equal(sentry.LevelFatal))
		Expect(SentryLevel(zapcore.FatalLevel)).To(Equal(sentry.LevelFatal))
	})

	It("preserves structured fields from With and per-call logs and extracts exceptions", func() {
		boom := errors.New("database unreachable")
		sugar := log.Sugar().With("guild_id", "123")
		sugar.Errorw("boom", "error", boom, "user_id", "456")

		Expect(captured).To(HaveLen(1))

		event := captured[0]
		Expect(event.Message).To(Equal("boom"))
		Expect(event.Level).To(Equal(sentry.LevelError))

		fields := event.Contexts["fields"]
		Expect(fields).To(HaveKeyWithValue("guild_id", "123"))
		Expect(fields).To(HaveKeyWithValue("user_id", "456"))
		Expect(fields).To(HaveKeyWithValue("error", "database unreachable"))

		Expect(event.Exception).NotTo(BeEmpty())
		Expect(event.Exception[0].Value).To(Equal("database unreachable"))
		Expect(event.Exception[0].Type).NotTo(BeEmpty())
	})

	It("does not leak fields between sibling or parent loggers", func() {
		parent := log.With(zap.String("scope", "root"))
		childA := parent.With(zap.String("child", "a"))
		childB := parent.With(zap.String("child", "b"))

		childA.Warn("from a")
		childB.Warn("from b")
		parent.Warn("from parent")

		Expect(captured).To(HaveLen(3))
		Expect(captured[0].Contexts["fields"]).To(Equal(sentry.Context{"scope": "root", "child": "a"}))
		Expect(captured[1].Contexts["fields"]).To(Equal(sentry.Context{"scope": "root", "child": "b"}))
		Expect(captured[2].Contexts["fields"]).To(Equal(sentry.Context{"scope": "root"}))
	})

	It("preserves entry stack traces", func() {
		stackLog := log.WithOptions(zap.AddStacktrace(zapcore.ErrorLevel))
		stackLog.Error("panic recovered")

		Expect(captured).To(HaveLen(1))
		Expect(captured[0].Contexts["fields"]).To(HaveKey("stacktrace"))
		Expect(captured[0].Contexts["fields"]["stacktrace"]).To(ContainSubstring("logger_test.go"))
	})
})
