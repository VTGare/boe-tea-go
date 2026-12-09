package bot

import (
	"context"
	"errors"
	"testing"

	"github.com/VTGare/boe-tea-go/internal/widget"
	"github.com/VTGare/boe-tea-go/repost"
	"github.com/VTGare/boe-tea-go/store"
	"github.com/VTGare/gumi/v2"
	gt "github.com/VTGare/gumi/v2/gumitest"
	disgobot "github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/gateway"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"go.uber.org/zap"
)

func TestBot(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Bot Suite")
}

type recordingGateway struct {
	gateway.Gateway
	onClose func()
	openErr error
}

func (g *recordingGateway) Open(_ context.Context) error {
	return g.openErr
}

func (g *recordingGateway) Close(_ context.Context) {
	if g.onClose != nil {
		g.onClose()
	}
}

type recordingReposts struct {
	repost.Store
	onClose func()
}

func (r *recordingReposts) Close() error {
	if r.onClose != nil {
		r.onClose()
	}

	return nil
}

type recordingStore struct {
	store.Store
	onClose func()
}

func (s *recordingStore) Close(_ context.Context) error {
	if s.onClose != nil {
		s.onClose()
	}

	return nil
}

var _ = Describe("Bot lifecycle", func() {
	It("closes client, then reposts, then store during shutdown", func() {
		var order []string

		b := &Bot{
			Client:  &disgobot.Client{Gateway: &recordingGateway{onClose: func() { order = append(order, "client") }}},
			Reposts: &recordingReposts{onClose: func() { order = append(order, "reposts") }},
			Store:   &recordingStore{onClose: func() { order = append(order, "store") }},
		}

		b.shutdown(context.Background())

		Expect(order).To(Equal([]string{"client", "reposts", "store"}))
	})

	It("handles nil resources safely during shutdown", func() {
		Expect(func() {
			(&Bot{}).shutdown(context.Background())
		}).NotTo(Panic())

		var order []string
		b := &Bot{
			Reposts: &recordingReposts{onClose: func() { order = append(order, "reposts") }},
			Store:   &recordingStore{onClose: func() { order = append(order, "store") }},
		}

		b.shutdown(context.Background())

		Expect(order).To(Equal([]string{"reposts", "store"}))
	})

	It("initializes state before listeners and returns nil on context cancellation", func() {
		var order []string

		client, _ := gt.NewClient()
		client.EventManager = disgobot.NewEventManager(client)
		client.Gateway = &recordingGateway{onClose: func() { order = append(order, "client") }}

		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		b := &Bot{
			Log:              zap.NewNop().Sugar(),
			Router:           gumi.New(gumi.Config{}),
			Client:           client,
			Reposts:          &recordingReposts{onClose: func() { order = append(order, "reposts") }},
			Store:            &recordingStore{onClose: func() { order = append(order, "store") }},
			WidgetDispatcher: widget.NewDispatcher(),
		}

		err := b.Start(ctx)

		Expect(err).NotTo(HaveOccurred())
		Expect(b.Context).To(Equal(ctx))
		Expect(b.Stats).NotTo(BeNil())
		Expect(b.StartTime).NotTo(BeZero())
		Expect(order).To(Equal([]string{"client", "reposts", "store"}))
	})

	It("shuts down resources when opening the gateway fails", func() {
		var order []string
		openErr := errors.New("dial failed")

		client, _ := gt.NewClient()
		client.EventManager = disgobot.NewEventManager(client)
		client.Gateway = &recordingGateway{
			openErr: openErr,
			onClose: func() { order = append(order, "client") },
		}

		b := &Bot{
			Log:              zap.NewNop().Sugar(),
			Router:           gumi.New(gumi.Config{}),
			Client:           client,
			Reposts:          &recordingReposts{onClose: func() { order = append(order, "reposts") }},
			Store:            &recordingStore{onClose: func() { order = append(order, "store") }},
			WidgetDispatcher: widget.NewDispatcher(),
		}

		err := b.Start(context.Background())

		Expect(err).To(MatchError(openErr))
		Expect(order).To(Equal([]string{"client", "reposts", "store"}))
	})
})
