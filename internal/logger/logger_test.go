package logger

import (
	"encoding/json"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/getsentry/sentry-go"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

type typedNilError struct {
	msg string
}

func (e *typedNilError) Error() string {
	return e.msg
}

func TestLogger(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Logger Suite")
}

var _ = Describe("sentryCore", func() {
	var (
		captured   []*sentry.Event
		flushCalls int
		log        *zap.Logger
	)

	BeforeEach(func() {
		captured = nil
		flushCalls = 0
		core := newSentryCore(
			func(event *sentry.Event) *sentry.EventID {
				captured = append(captured, event)
				return nil
			},
			func(time.Duration) bool {
				flushCalls++
				return true
			},
		)
		log = zap.New(core)
	})

	It("ignores debug, info, and warn and captures error and dpanic", func() {
		log.Debug("debug message")
		log.Info("info message")
		log.Warn("warn message")
		log.Error("error message")
		log.DPanic("dpanic message")

		Expect(captured).To(HaveLen(2))

		Expect(captured[0].Level).To(Equal(sentry.LevelError))
		Expect(captured[0].Message).To(Equal("error message"))
		Expect(captured[0].Contexts).To(BeEmpty())

		Expect(captured[1].Level).To(Equal(sentry.LevelFatal))
		Expect(captured[1].Message).To(Equal("dpanic message"))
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

		childA.Error("from a")
		childB.Error("from b")
		parent.Error("from parent")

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

	It("sanitizes non-JSON-marshalable fields so events remain serializable", func() {
		log.Error("bad fields",
			zap.Any("fn", func() {}),
			zap.Float64("nan", math.NaN()),
			zap.Float64("inf", math.Inf(1)),
			zap.Any("ch", make(chan int)),
			zap.String("ok", "kept"),
		)

		Expect(captured).To(HaveLen(1))

		fields := captured[0].Contexts["fields"]
		Expect(fields["ok"]).To(Equal("kept"))
		Expect(fields["fn"]).To(BeAssignableToTypeOf(""))
		Expect(fields["nan"]).To(Equal("NaN"))
		Expect(fields["inf"]).To(Equal("+Inf"))
		Expect(fields["ch"]).To(BeAssignableToTypeOf(""))

		_, err := json.Marshal(captured[0])
		Expect(err).NotTo(HaveOccurred())
	})

	It("ignores typed-nil error fields without panicking", func() {
		var nilErr *typedNilError

		Expect(func() {
			log.Error("typed nil", zap.Error(nilErr))
			log.Sugar().With("error", nilErr).Error("typed nil sugar")
		}).NotTo(Panic())

		Expect(captured).To(HaveLen(2))
		Expect(captured[0].Exception).To(BeEmpty())
		Expect(captured[1].Exception).To(BeEmpty())
	})

	It("combines multiple error fields into one exception tree with unique IDs", func() {
		first := errors.New("first error")
		second := errors.New("second error")

		log.With(zap.NamedError("cause", first)).Error("multiple failures", zap.Error(second))

		Expect(captured).To(HaveLen(1))
		excs := captured[0].Exception
		Expect(len(excs)).To(BeNumerically(">=", 2))

		seenIDs := make(map[int]struct{}, len(excs))
		var values []string
		for _, exc := range excs {
			values = append(values, exc.Value)
			if exc.Mechanism != nil {
				Expect(seenIDs).NotTo(HaveKey(exc.Mechanism.ExceptionID))
				seenIDs[exc.Mechanism.ExceptionID] = struct{}{}
			}
		}

		Expect(values).To(ContainElements("first error", "second error"))
	})

	It("flushes on DPanic and higher levels but not on Error", func() {
		log.Error("regular error")
		Expect(flushCalls).To(Equal(0))

		log.DPanic("fatal-like error")
		Expect(flushCalls).To(Equal(1))

		Expect(log.Sync()).To(Succeed())
		Expect(flushCalls).To(Equal(2))
	})

	It("sets a distinct fingerprint when panic fields are present", func() {
		log.Sugar().With("command", "art", "panic", "nil pointer").Error("recovered")
		log.Sugar().With("command", "sauce", "panic", "index out of range").Error("recovered")

		Expect(captured).To(HaveLen(2))
		Expect(captured[0].Fingerprint).To(Equal([]string{"panic", "art", "nil pointer"}))
		Expect(captured[1].Fingerprint).To(Equal([]string{"panic", "sauce", "index out of range"}))
	})
})
