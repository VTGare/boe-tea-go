package widget

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	gt "github.com/VTGare/gumi/v2/gumitest"
	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/snowflake/v2"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var errTestFailure = errors.New("test failure")

type testUserErr struct {
	msg string
}

func (e testUserErr) Error() string {
	return e.msg
}

func (e testUserErr) UserMessage() string {
	return e.msg
}

const (
	author   snowflake.ID = 7
	stranger snowflake.ID = 8
)

func testPages() []*discord.Embed {
	return []*discord.Embed{{Title: "one"}, {Title: "two"}, {Title: "three"}}
}

func click(c *bot.Client, userID snowflake.ID, customID string) *events.ComponentInteractionCreate {
	e := gt.Button(userID, customID).Event(c)

	return &events.ComponentInteractionCreate{
		GenericEvent:         e.GenericEvent,
		ComponentInteraction: e.Interaction.(discord.ComponentInteraction),
		Respond:              e.Respond,
	}
}

func embedTitle(response map[string]any) string {
	embeds, _ := response["embeds"].([]any)
	if len(embeds) == 0 {
		return ""
	}

	title, _ := embeds[0].(map[string]any)["title"].(string)

	return title
}

func ephemeral(response map[string]any) bool {
	flags, _ := response["flags"].(float64)

	return discord.MessageFlags(flags).Has(discord.MessageFlagEphemeral)
}

func actionID(w *Widget, action Action) string {
	return customID(w.id, action)
}

var _ = Describe("Custom IDs", func() {
	It("round-trips widget IDs and actions", func() {
		for a := ActionFirstPage; a <= ActionStop; a++ {
			wid, got, ok := parseCustomID(customID("abc123", a))

			Expect(ok).To(BeTrue())
			Expect(wid).To(Equal("abc123"))
			Expect(got).To(Equal(a))
		}
	})

	It("rejects foreign IDs", func() {
		for _, id := range []string{"", "other:page:abc:next", "boe:page:abc", "boe:page:abc:bogus"} {
			_, _, ok := parseCustomID(id)

			Expect(ok).To(BeFalse(), "expected %q to be rejected", id)
		}
	})
})

var _ = Describe("Controls", func() {
	It("renders nothing for a single page", func() {
		w := New(author, testPages()[:1])

		Expect(w.Controls()).To(BeEmpty())
	})

	It("disables backward controls on the first page", func() {
		w := New(author, testPages())
		row, ok := w.Controls()[0].(discord.ActionRowComponent)

		Expect(ok).To(BeTrue())
		Expect(row.Components).To(HaveLen(5))

		buttons := make([]discord.ButtonComponent, 0, 5)
		for _, c := range row.Components {
			button, ok := c.(discord.ButtonComponent)

			Expect(ok).To(BeTrue())
			buttons = append(buttons, button)
		}

		Expect(buttons[0].Disabled).To(BeTrue())
		Expect(buttons[1].Disabled).To(BeTrue())
		Expect(buttons[2].Disabled).To(BeFalse())
		Expect(buttons[3].Disabled).To(BeFalse())
		Expect(buttons[4].Disabled).To(BeFalse())
	})
})

var _ = Describe("Embeds", func() {
	It("skips nil entries", func() {
		got := Embeds([]*discord.Embed{{Title: "one"}, nil, {Title: "three"}})

		Expect(got).To(Equal([]discord.Embed{{Title: "one"}, {Title: "three"}}))
	})
})

var _ = Describe("Widget", func() {
	var (
		c    *bot.Client
		rec  *gt.Recorder
		disp *Dispatcher
	)

	BeforeEach(func() {
		c, rec = gt.NewClient()
		disp = NewDispatcher()
	})

	serveWidget := func(ctx context.Context, w *Widget) chan error {
		w.Timeout = 5 * time.Second

		done := make(chan error, 1)
		go func() {
			done <- w.Serve(ctx, disp)
		}()

		Eventually(func() bool {
			_, ok := disp.lookup(w.id)
			return ok
		}).Should(BeTrue())

		return done
	}

	It("flips pages on the author's buttons", func() {
		w := New(author, testPages())
		done := serveWidget(context.Background(), w)

		disp.Handle(click(c, author, actionID(w, ActionNextPage)))

		Eventually(rec.Responses).Should(HaveLen(1))
		Expect(rec.ResponseTypes()[0]).To(Equal(discord.InteractionResponseTypeUpdateMessage))
		Expect(rec.Responses()[0]["embeds"]).To(HaveLen(1))
		Expect(embedTitle(rec.Responses()[0])).To(Equal("two"))

		disp.Handle(click(c, author, actionID(w, ActionLastPage)))

		Eventually(rec.Responses).Should(HaveLen(2))
		Expect(embedTitle(rec.Responses()[1])).To(Equal("three"))

		disp.Handle(click(c, author, actionID(w, ActionFirstPage)))

		Eventually(rec.Responses).Should(HaveLen(3))
		Expect(embedTitle(rec.Responses()[2])).To(Equal("one"))

		disp.Handle(click(c, author, actionID(w, ActionStop)))

		Eventually(done).Should(Receive(Succeed()))
	})

	It("strips buttons on stop", func() {
		w := New(author, testPages())
		done := serveWidget(context.Background(), w)

		disp.Handle(click(c, author, actionID(w, ActionStop)))

		Eventually(done).Should(Receive(Succeed()))
		Eventually(rec.Responses).Should(HaveLen(1))
		Expect(rec.ResponseTypes()[0]).To(Equal(discord.InteractionResponseTypeUpdateMessage))
		Expect(rec.Responses()[0]).To(HaveKeyWithValue("components", BeEmpty()))
	})

	It("rejects other users without flipping", func() {
		w := New(author, testPages())
		done := serveWidget(context.Background(), w)

		disp.Handle(click(c, stranger, actionID(w, ActionNextPage)))

		Eventually(rec.Responses).Should(HaveLen(1))
		Expect(rec.ResponseTypes()[0]).To(Equal(discord.InteractionResponseTypeCreateMessage))
		Expect(ephemeral(rec.Responses()[0])).To(BeTrue())

		Consistently(done, 50*time.Millisecond).ShouldNot(Receive())

		disp.Handle(click(c, author, actionID(w, ActionStop)))
		Eventually(done).Should(Receive(Succeed()))
	})

	It("expires menus that are gone", func() {
		w := New(author, testPages())

		disp.Handle(click(c, author, actionID(w, ActionNextPage)))

		Eventually(rec.Responses).Should(HaveLen(1))
		Expect(rec.Responses()[0]["content"]).To(Equal("This menu has expired."))
	})

	It("ignores other components", func() {
		w := New(author, testPages())
		done := serveWidget(context.Background(), w)

		disp.Handle(click(c, author, "other:thing"))
		disp.Handle(click(c, author, "rt:settings:x"))

		Consistently(rec.Responses, 50*time.Millisecond).Should(BeEmpty())

		disp.Handle(click(c, author, actionID(w, ActionStop)))
		Eventually(done).Should(Receive(Succeed()))
	})

	It("accepts clicks after Attach before Serve starts", func() {
		w := New(author, testPages())
		w.Attach(context.Background(), disp)

		disp.Handle(click(c, author, actionID(w, ActionNextPage)))

		Eventually(rec.Responses).Should(HaveLen(1))
		Expect(embedTitle(rec.Responses()[0])).To(Equal("two"))

		done := serveWidget(context.Background(), w)

		disp.Handle(click(c, author, actionID(w, ActionNextPage)))
		Eventually(rec.Responses).Should(HaveLen(2))
		Expect(embedTitle(rec.Responses()[1])).To(Equal("three"))

		disp.Handle(click(c, author, actionID(w, ActionStop)))
		Eventually(done).Should(Receive(Succeed()))
	})

	It("exits Serve immediately when Stop arrives between Attach and Serve", func() {
		w := New(author, testPages())
		w.Attach(context.Background(), disp)

		disp.Handle(click(c, author, actionID(w, ActionStop)))

		Expect(w.Serve(context.Background(), disp)).To(Succeed())

		_, ok := disp.lookup(w.id)
		Expect(ok).To(BeFalse())
	})

	It("detaches cleanly and stops the widget when Attach's cleanup runs on send failure", func() {
		w := New(author, testPages())
		detach := w.Attach(context.Background(), disp)

		_, ok := disp.lookup(w.id)
		Expect(ok).To(BeTrue())

		detach()

		_, ok = disp.lookup(w.id)
		Expect(ok).To(BeFalse())

		w.mu.Lock()
		stopped := w.stopped
		w.mu.Unlock()
		Expect(stopped).To(BeTrue())

		// Direct clicks and subsequent Serve calls both no-op after detach.
		w.click(disp, click(c, author, actionID(w, ActionNextPage)), ActionNextPage)
		Eventually(rec.Responses).Should(HaveLen(1))
		Expect(rec.Responses()[0]["content"]).To(Equal("This menu has expired."))

		Expect(w.Serve(context.Background(), disp)).To(Succeed())
		_, ok = disp.lookup(w.id)
		Expect(ok).To(BeFalse())
	})

	It("loads nil pages on demand via defer and edit, then caches them", func() {
		var calls atomic.Int32

		pages := []*discord.Embed{{Title: "one"}, nil, {Title: "three"}}
		w := New(author, pages).WithLoader(func(_ context.Context, page int) (*discord.Embed, error) {
			calls.Add(1)
			Expect(page).To(Equal(1))

			return &discord.Embed{Title: "loaded two"}, nil
		})
		done := serveWidget(context.Background(), w)

		disp.Handle(click(c, author, actionID(w, ActionNextPage)))
		Eventually(rec.Responses).Should(HaveLen(1))
		Expect(rec.ResponseTypes()[0]).To(Equal(discord.InteractionResponseTypeDeferredUpdateMessage))
		Eventually(rec.Edits).Should(HaveLen(1))
		Expect(embedTitle(rec.Edits()[0].Body)).To(Equal("loaded two"))
		Expect(calls.Load()).To(Equal(int32(1)))

		disp.Handle(click(c, author, actionID(w, ActionFirstPage)))
		disp.Handle(click(c, author, actionID(w, ActionNextPage)))

		Eventually(rec.Responses).Should(HaveLen(3))
		Expect(rec.ResponseTypes()[1]).To(Equal(discord.InteractionResponseTypeUpdateMessage))
		Expect(rec.ResponseTypes()[2]).To(Equal(discord.InteractionResponseTypeUpdateMessage))
		Expect(embedTitle(rec.Responses()[2])).To(Equal("loaded two"))
		Expect(calls.Load()).To(Equal(int32(1)))
		Expect(rec.Edits()).To(HaveLen(1))

		disp.Handle(click(c, author, actionID(w, ActionStop)))
		Eventually(done).Should(Receive(Succeed()))
	})

	It("defers before running a slow loader", func() {
		started := make(chan struct{})
		release := make(chan struct{})

		pages := []*discord.Embed{{Title: "one"}, nil}
		w := New(author, pages).WithLoader(func(_ context.Context, _ int) (*discord.Embed, error) {
			close(started)
			<-release

			return &discord.Embed{Title: "slow two"}, nil
		})
		done := serveWidget(context.Background(), w)

		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			disp.Handle(click(c, author, actionID(w, ActionNextPage)))
		}()

		Eventually(started).Should(BeClosed())
		Expect(rec.ResponseTypes()).To(Equal([]discord.InteractionResponseType{
			discord.InteractionResponseTypeDeferredUpdateMessage,
		}))
		Expect(rec.Edits()).To(BeEmpty())

		close(release)
		wg.Wait()

		Expect(rec.Edits()).To(HaveLen(1))
		Expect(embedTitle(rec.Edits()[0].Body)).To(Equal("slow two"))

		disp.Handle(click(c, author, actionID(w, ActionStop)))
		Eventually(done).Should(Receive(Succeed()))
	})

	It("aborts before calling loader when DeferUpdateMessage fails", func() {
		var calls atomic.Int32

		pages := []*discord.Embed{{Title: "one"}, nil}
		w := New(author, pages).WithLoader(func(_ context.Context, _ int) (*discord.Embed, error) {
			calls.Add(1)
			return &discord.Embed{Title: "never"}, nil
		})
		w.resp.deferUpdate = func(*events.ComponentInteractionCreate) error {
			return errTestFailure
		}
		done := serveWidget(context.Background(), w)

		disp.Handle(click(c, author, actionID(w, ActionNextPage)))

		Expect(calls.Load()).To(Equal(int32(0)))
		w.mu.Lock()
		cur := w.current
		w.mu.Unlock()
		Expect(cur).To(Equal(0))

		disp.Handle(click(c, author, actionID(w, ActionStop)))
		Eventually(done).Should(Receive(Succeed()))
	})

	It("does not advance current page when UpdateMessage fails", func() {
		var failUpdate atomic.Bool
		failUpdate.Store(true)

		w := New(author, testPages())
		w.resp.update = func(e *events.ComponentInteractionCreate, update discord.MessageUpdate) error {
			if failUpdate.Load() {
				return errTestFailure
			}

			return e.UpdateMessage(update)
		}
		done := serveWidget(context.Background(), w)

		disp.Handle(click(c, author, actionID(w, ActionNextPage)))

		w.mu.Lock()
		cur := w.current
		w.mu.Unlock()
		Expect(cur).To(Equal(0))

		failUpdate.Store(false)
		disp.Handle(click(c, author, actionID(w, ActionNextPage)))

		Eventually(rec.Responses).Should(HaveLen(1))
		Expect(embedTitle(rec.Responses()[0])).To(Equal("two"))

		w.mu.Lock()
		cur = w.current
		w.mu.Unlock()
		Expect(cur).To(Equal(1))

		disp.Handle(click(c, author, actionID(w, ActionStop)))
		Eventually(done).Should(Receive(Succeed()))
	})

	It("does not advance current page when UpdateInteractionResponse fails", func() {
		pages := []*discord.Embed{{Title: "one"}, nil}
		w := New(author, pages).WithLoader(func(_ context.Context, _ int) (*discord.Embed, error) {
			return &discord.Embed{Title: "loaded two"}, nil
		})
		w.resp.editResponse = func(*events.ComponentInteractionCreate, discord.MessageUpdate) error {
			return errTestFailure
		}
		done := serveWidget(context.Background(), w)

		disp.Handle(click(c, author, actionID(w, ActionNextPage)))

		Eventually(rec.Responses).Should(HaveLen(1))
		Expect(rec.ResponseTypes()[0]).To(Equal(discord.InteractionResponseTypeDeferredUpdateMessage))

		w.mu.Lock()
		cur := w.current
		w.mu.Unlock()
		Expect(cur).To(Equal(0))

		disp.Handle(click(c, author, actionID(w, ActionStop)))
		Eventually(done).Should(Receive(Succeed()))
	})

	It("treats a nil embed from loader as an error and sends an ephemeral followup", func() {
		var (
			mu      sync.Mutex
			gotErrs []error
		)

		pages := []*discord.Embed{{Title: "one"}, nil}
		w := New(author, pages).
			WithLoader(func(_ context.Context, _ int) (*discord.Embed, error) {
				return nil, nil
			}).
			WithErrorHandler(func(err error) {
				mu.Lock()
				gotErrs = append(gotErrs, err)
				mu.Unlock()
			})
		done := serveWidget(context.Background(), w)

		disp.Handle(click(c, author, actionID(w, ActionNextPage)))

		Eventually(rec.Followups).Should(HaveLen(1))
		Expect(ephemeral(rec.Followups()[0].Body)).To(BeTrue())
		Expect(rec.Followups()[0].Body["content"]).To(Equal("Something went wrong."))
		Expect(rec.Edits()).To(BeEmpty())

		mu.Lock()
		Expect(gotErrs).To(ConsistOf(MatchError(errNilPage)))
		mu.Unlock()

		w.mu.Lock()
		cur := w.current
		w.mu.Unlock()
		Expect(cur).To(Equal(0))

		disp.Handle(click(c, author, actionID(w, ActionStop)))
		Eventually(done).Should(Receive(Succeed()))
	})

	It("invokes loader only once for concurrent duplicate clicks on an unloaded page", func() {
		started := make(chan struct{})
		release := make(chan struct{})
		var calls atomic.Int32

		pages := []*discord.Embed{{Title: "one"}, nil, {Title: "three"}}
		w := New(author, pages).WithLoader(func(_ context.Context, _ int) (*discord.Embed, error) {
			if calls.Add(1) == 1 {
				close(started)
			}
			<-release

			return &discord.Embed{Title: "loaded two"}, nil
		})
		done := serveWidget(context.Background(), w)

		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			disp.Handle(click(c, author, actionID(w, ActionNextPage)))
		}()

		Eventually(started).Should(BeClosed())

		// Second click for the same unloaded page while the first is in flight.
		disp.Handle(click(c, author, actionID(w, ActionNextPage)))

		close(release)
		wg.Wait()

		Expect(calls.Load()).To(Equal(int32(1)))
		Expect(rec.ResponseTypes()).To(Equal([]discord.InteractionResponseType{
			discord.InteractionResponseTypeDeferredUpdateMessage,
			discord.InteractionResponseTypeDeferredUpdateMessage,
		}))
		Expect(rec.Edits()).To(HaveLen(1))
		Expect(embedTitle(rec.Edits()[0].Body)).To(Equal("loaded two"))

		w.mu.Lock()
		cur := w.current
		w.mu.Unlock()
		Expect(cur).To(Equal(1))

		disp.Handle(click(c, author, actionID(w, ActionStop)))
		Eventually(done).Should(Receive(Succeed()))
	})

	It("does not revert current page when a slow load is superseded by a newer click", func() {
		started := make(chan struct{})
		release := make(chan struct{})

		pages := []*discord.Embed{{Title: "one"}, nil, {Title: "three"}}
		w := New(author, pages).WithLoader(func(_ context.Context, _ int) (*discord.Embed, error) {
			close(started)
			<-release

			return &discord.Embed{Title: "late two"}, nil
		})
		done := serveWidget(context.Background(), w)

		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			disp.Handle(click(c, author, actionID(w, ActionNextPage)))
		}()

		Eventually(started).Should(BeClosed())

		disp.Handle(click(c, author, actionID(w, ActionLastPage)))
		Eventually(rec.Responses).Should(HaveLen(2))
		Expect(rec.ResponseTypes()[1]).To(Equal(discord.InteractionResponseTypeUpdateMessage))
		Expect(embedTitle(rec.Responses()[1])).To(Equal("three"))

		close(release)
		wg.Wait()

		Expect(rec.Edits()).To(BeEmpty())

		w.mu.Lock()
		cur := w.current
		cached := w.Pages[1]
		w.mu.Unlock()
		Expect(cur).To(Equal(2))
		Expect(cached).NotTo(BeNil())
		Expect(cached.Title).To(Equal("late two"))

		disp.Handle(click(c, author, actionID(w, ActionStop)))
		Eventually(done).Should(Receive(Succeed()))
	})

	It("runs the loader outside the mutex with a bounded context cancelled on shutdown", func() {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		started := make(chan struct{})
		loaderDone := make(chan error, 1)
		var hasDeadline atomic.Bool

		pages := []*discord.Embed{{Title: "one"}, nil}
		w := New(author, pages).WithLoader(func(loadCtx context.Context, _ int) (*discord.Embed, error) {
			_, ok := loadCtx.Deadline()
			hasDeadline.Store(ok)
			close(started)

			<-loadCtx.Done()
			loaderDone <- loadCtx.Err()

			return nil, loadCtx.Err()
		})

		var errCalls atomic.Int32
		w.WithErrorHandler(func(error) { errCalls.Add(1) })

		done := serveWidget(ctx, w)

		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			disp.Handle(click(c, author, actionID(w, ActionNextPage)))
		}()

		Eventually(started).Should(BeClosed())
		Expect(hasDeadline.Load()).To(BeTrue())

		// Calling Controls proves w.mu is not held while the loader runs.
		Expect(w.Controls()).NotTo(BeEmpty())

		cancel()

		Eventually(loaderDone).Should(Receive(MatchError(context.Canceled)))
		Eventually(done).Should(Receive(Succeed()))
		wg.Wait()

		_, ok := disp.lookup(w.id)
		Expect(ok).To(BeFalse())
		Expect(errCalls.Load()).To(Equal(int32(0)))
	})

	It("never re-attaches buttons when a racing loader finishes after Stop", func() {
		started := make(chan struct{})
		release := make(chan struct{})

		pages := []*discord.Embed{{Title: "one"}, nil}
		w := New(author, pages).WithLoader(func(_ context.Context, _ int) (*discord.Embed, error) {
			close(started)
			<-release

			return &discord.Embed{Title: "late two"}, nil
		})
		done := serveWidget(context.Background(), w)

		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			disp.Handle(click(c, author, actionID(w, ActionNextPage)))
		}()

		Eventually(started).Should(BeClosed())

		disp.Handle(click(c, author, actionID(w, ActionStop)))
		Eventually(done).Should(Receive(Succeed()))

		close(release)
		wg.Wait()

		Eventually(rec.Responses).Should(HaveLen(2))
		types := rec.ResponseTypes()
		responses := rec.Responses()

		updateCount := 0
		for i, typ := range types {
			if typ == discord.InteractionResponseTypeUpdateMessage {
				updateCount++
				Expect(responses[i]).To(HaveKeyWithValue("components", BeEmpty()))
			}
		}

		Expect(updateCount).To(Equal(1))
		Expect(rec.Edits()).To(BeEmpty())
	})

	It("reports loader errors once without stopping the widget", func() {
		var (
			mu       sync.Mutex
			gotErrs  []error
			failNext atomic.Bool
		)
		failNext.Store(true)

		pages := []*discord.Embed{{Title: "one"}, nil, {Title: "three"}}
		w := New(author, pages).
			WithLoader(func(_ context.Context, _ int) (*discord.Embed, error) {
				if failNext.Load() {
					return nil, errTestFailure
				}

				return &discord.Embed{Title: "recovered"}, nil
			}).
			WithErrorHandler(func(err error) {
				mu.Lock()
				gotErrs = append(gotErrs, err)
				mu.Unlock()
			})

		done := serveWidget(context.Background(), w)

		disp.Handle(click(c, author, actionID(w, ActionNextPage)))

		Eventually(rec.Responses).Should(HaveLen(1))
		Expect(rec.ResponseTypes()[0]).To(Equal(discord.InteractionResponseTypeDeferredUpdateMessage))
		Eventually(rec.Followups).Should(HaveLen(1))
		Expect(ephemeral(rec.Followups()[0].Body)).To(BeTrue())
		Expect(rec.Followups()[0].Body["content"]).To(Equal("Something went wrong."))
		Expect(rec.Edits()).To(BeEmpty())

		mu.Lock()
		Expect(gotErrs).To(ConsistOf(MatchError(errTestFailure)))
		mu.Unlock()

		Consistently(done, 50*time.Millisecond).ShouldNot(Receive())

		// Page didn't advance on error, so Next retries page 1 and succeeds.
		failNext.Store(false)
		disp.Handle(click(c, author, actionID(w, ActionNextPage)))

		Eventually(rec.Responses).Should(HaveLen(2))
		Expect(rec.ResponseTypes()[1]).To(Equal(discord.InteractionResponseTypeDeferredUpdateMessage))
		Eventually(rec.Edits).Should(HaveLen(1))
		Expect(embedTitle(rec.Edits()[0].Body)).To(Equal("recovered"))

		disp.Handle(click(c, author, actionID(w, ActionStop)))
		Eventually(done).Should(Receive(Succeed()))
	})

	It("shows UserMessage for user-facing loader errors", func() {
		pages := []*discord.Embed{{Title: "one"}, nil}
		w := New(author, pages).WithLoader(func(context.Context, int) (*discord.Embed, error) {
			return nil, testUserErr{msg: "Artwork not found."}
		})
		done := serveWidget(context.Background(), w)

		disp.Handle(click(c, author, actionID(w, ActionNextPage)))

		Eventually(rec.Responses).Should(HaveLen(1))
		Expect(rec.ResponseTypes()[0]).To(Equal(discord.InteractionResponseTypeDeferredUpdateMessage))
		Eventually(rec.Followups).Should(HaveLen(1))
		Expect(ephemeral(rec.Followups()[0].Body)).To(BeTrue())
		Expect(rec.Followups()[0].Body["content"]).To(Equal("Artwork not found."))

		disp.Handle(click(c, author, actionID(w, ActionStop)))
		Eventually(done).Should(Receive(Succeed()))
	})

	It("terminates Serve and detaches when ctx is cancelled", func() {
		ctx, cancel := context.WithCancel(context.Background())
		w := New(author, testPages())
		done := serveWidget(ctx, w)

		cancel()

		Eventually(done).Should(Receive(Succeed()))

		_, ok := disp.lookup(w.id)
		Expect(ok).To(BeFalse())

		disp.Handle(click(c, author, actionID(w, ActionNextPage)))
		Eventually(rec.Responses).Should(HaveLen(1))
		Expect(rec.Responses()[0]["content"]).To(Equal("This menu has expired."))
	})

	It("returns immediately for a single page", func() {
		w := New(author, testPages()[:1])

		Expect(w.Serve(context.Background(), disp)).To(Succeed())
	})

	It("ends on timeout", func() {
		w := New(author, testPages())
		w.Timeout = 20 * time.Millisecond

		Expect(w.Serve(context.Background(), disp)).To(Succeed())

		disp.Handle(click(c, author, actionID(w, ActionNextPage)))

		Eventually(rec.Responses).Should(HaveLen(1))
		Expect(rec.Responses()[0]["content"]).To(Equal("This menu has expired."))
	})

	It("resets the idle timeout on button clicks and expires after going idle", func() {
		w := New(author, testPages())
		w.Timeout = 90 * time.Millisecond

		done := make(chan error, 1)
		go func() {
			done <- w.Serve(context.Background(), disp)
		}()

		Eventually(func() bool {
			_, ok := disp.lookup(w.id)
			return ok
		}).Should(BeTrue())

		// Keep clicking before the 90ms window elapses; total elapsed > 120ms.
		for range 3 {
			time.Sleep(45 * time.Millisecond)
			disp.Handle(click(c, author, actionID(w, ActionNextPage)))
			Expect(done).NotTo(Receive())
		}

		// Once idle, Serve exits cleanly after the timeout.
		Eventually(done, 500*time.Millisecond).Should(Receive(Succeed()))
		_, ok := disp.lookup(w.id)
		Expect(ok).To(BeFalse())
	})
})
