package widget

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/snowflake/v2"
)

// DefaultTimeout is how long a widget accepts clicks.
const DefaultTimeout = 2 * time.Minute

const loadTimeout = 5 * time.Second

var errNilPage = errors.New("widget: page loader returned nil embed")

type responder struct {
	update            func(*events.ComponentInteractionCreate, discord.MessageUpdate) error
	deferUpdate       func(*events.ComponentInteractionCreate) error
	editResponse      func(*events.ComponentInteractionCreate, discord.MessageUpdate) error
	ephemeral         func(*events.ComponentInteractionCreate, string) error
	followupEphemeral func(*events.ComponentInteractionCreate, string) error
}

// customPrefix marks widget button IDs so the Dispatcher can ignore
// other components.
const customPrefix = "boe:page"

type Action int

const (
	ActionFirstPage Action = iota
	ActionPreviousPage
	ActionNextPage
	ActionLastPage
	ActionStop
)

func (a Action) String() string {
	switch a {
	case ActionFirstPage:
		return "first"
	case ActionPreviousPage:
		return "prev"
	case ActionNextPage:
		return "next"
	case ActionLastPage:
		return "last"
	case ActionStop:
		return "stop"
	}

	return "unknown"
}

type Widget struct {
	author snowflake.ID
	// Nil entries are loaded on demand by loader when navigated to.
	Pages   []*discord.Embed
	current int
	loader  func(context.Context, int) (*discord.Embed, error)
	onError func(error)
	Timeout time.Duration

	mu      sync.Mutex
	ctx     context.Context
	stopped bool
	id      string
	done    chan struct{}
	reset   chan struct{}
	once    sync.Once
	seq     uint64
	loading map[int]uint64
	resp    responder
}

func New(author snowflake.ID, pages []*discord.Embed) *Widget {
	return &Widget{
		author:  author,
		Pages:   pages,
		Timeout: DefaultTimeout,
		id:      newWidgetID(),
		done:    make(chan struct{}),
		reset:   make(chan struct{}, 1),
		loading: make(map[int]uint64),
	}
}

// WithLoader sets the function used to load nil pages on demand.
func (w *Widget) WithLoader(fn func(ctx context.Context, page int) (*discord.Embed, error)) *Widget {
	w.mu.Lock()
	w.loader = fn
	w.mu.Unlock()

	return w
}

// WithErrorHandler sets a hook called when a page loader fails.
func (w *Widget) WithErrorHandler(fn func(error)) *Widget {
	w.mu.Lock()
	w.onError = fn
	w.mu.Unlock()

	return w
}

// Attach registers the widget before its message is sent so early clicks
// aren't rejected as expired. Call the returned function if sending fails.
func (w *Widget) Attach(ctx context.Context, d *Dispatcher) func() {
	if len(w.Pages) <= 1 {
		return func() {}
	}

	w.mu.Lock()
	if w.stopped {
		w.mu.Unlock()
		return func() {}
	}

	if ctx != nil {
		w.ctx = ctx
	}

	d.attach(w)
	w.mu.Unlock()

	return func() {
		w.mu.Lock()
		w.stopped = true
		w.stop()
		d.detach(w.id)
		w.mu.Unlock()
	}
}

// Controls renders the button row for the current page, or nil when there
// is nothing to flip through.
func (w *Widget) Controls() []discord.LayoutComponent {
	w.mu.Lock()
	defer w.mu.Unlock()

	return w.controls()
}

func (w *Widget) controls() []discord.LayoutComponent {
	return w.controlsFor(w.current)
}

func (w *Widget) controlsFor(page int) []discord.LayoutComponent {
	if len(w.Pages) <= 1 {
		return nil
	}

	last := len(w.Pages) - 1
	atFirst := page == 0
	atLast := page == last

	return []discord.LayoutComponent{
		discord.NewActionRow(
			w.button(ActionFirstPage, "First", discord.ButtonStyleSecondary, atFirst),
			w.button(ActionPreviousPage, "< Back", discord.ButtonStyleSecondary, atFirst),
			w.button(ActionStop, "Stop", discord.ButtonStyleDanger, false),
			w.button(ActionNextPage, "Next >", discord.ButtonStyleSecondary, atLast),
			w.button(ActionLastPage, "Last", discord.ButtonStyleSecondary, atLast),
		),
	}
}

func (w *Widget) button(action Action, label string, style discord.ButtonStyle, disabled bool) discord.InteractiveComponent {
	return discord.NewButton(style, label, customID(w.id, action), "", 0).WithDisabled(disabled)
}

// Serve blocks until the widget stops, times out, or ctx ends.
// Single-page widgets return immediately.
func (w *Widget) Serve(ctx context.Context, d *Dispatcher) error {
	if len(w.Pages) <= 1 {
		return nil
	}

	if ctx == nil {
		ctx = context.Background()
	}

	serveCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	w.mu.Lock()
	if w.stopped {
		d.detach(w.id)
		w.mu.Unlock()
		return nil
	}

	w.ctx = serveCtx
	d.attach(w)
	w.mu.Unlock()

	// Mark stopped before serveCtx is cancelled so in-flight loaders see
	// stopped=true instead of reporting cancellation as a user error.
	defer func() {
		w.mu.Lock()
		w.stopped = true
		d.detach(w.id)
		w.mu.Unlock()
	}()

	timeout := w.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	for {
		select {
		case <-serveCtx.Done():
			return nil
		case <-timer.C:
			return nil
		case <-w.done:
			return nil
		case <-w.reset:
			timer.Reset(timeout)
		}
	}
}

func (w *Widget) stop() {
	w.once.Do(func() { close(w.done) })
}

func (w *Widget) touch() {
	if w.reset == nil {
		return
	}

	select {
	case w.reset <- struct{}{}:
	default:
	}
}

func (w *Widget) baseCtx() context.Context {
	if w.ctx != nil {
		return w.ctx
	}

	return context.Background()
}

func (w *Widget) currentPage() *discord.Embed {
	if w.current < 0 || w.current >= len(w.Pages) {
		return nil
	}

	return w.Pages[w.current]
}

func (w *Widget) nextPage(action Action) int {
	switch action {
	case ActionFirstPage:
		return 0
	case ActionPreviousPage:
		if w.current > 0 {
			return w.current - 1
		}
	case ActionNextPage:
		if w.current < len(w.Pages)-1 {
			return w.current + 1
		}
	case ActionLastPage:
		return len(w.Pages) - 1
	}

	return w.current
}

// click applies a button press and always answers the interaction because
// Discord shows an error for unanswered clicks.
func (w *Widget) click(d *Dispatcher, e *events.ComponentInteractionCreate, action Action) {
	w.mu.Lock()
	if w.stopped {
		w.mu.Unlock()
		w.respondEphemeral(e, "This menu has expired.")
		return
	}

	if action == ActionStop {
		w.stopped = true
		w.seq++
		d.detach(w.id)
		page := w.currentPage()
		w.stop()
		w.mu.Unlock()

		_ = w.respondUpdate(e, page, []discord.LayoutComponent{})
		return
	}

	w.touch()

	if len(w.Pages) == 0 {
		w.mu.Unlock()
		_ = w.deferUpdate(e)
		return
	}

	next := w.nextPage(action)
	if w.Pages[next] != nil {
		w.seq++
		mySeq := w.seq
		page := w.Pages[next]
		controls := w.controlsFor(next)
		w.mu.Unlock()

		if err := w.respondUpdate(e, page, controls); err == nil {
			w.commitPage(next, mySeq)
		}

		return
	}

	if w.loader == nil {
		w.mu.Unlock()
		_ = w.deferUpdate(e)
		return
	}

	w.seq++
	mySeq := w.seq
	if _, inFlight := w.loading[next]; inFlight {
		w.loading[next] = mySeq
		w.mu.Unlock()

		_ = w.deferUpdate(e)
		return
	}
	w.mu.Unlock()

	w.clickUncached(e, next, mySeq)
}

func (w *Widget) clickUncached(e *events.ComponentInteractionCreate, next int, mySeq uint64) {
	// Acknowledge before loading so slow fetches don't miss Discord's 3s deadline.
	if err := w.deferUpdate(e); err != nil {
		return
	}

	w.mu.Lock()
	baseCtx := w.baseCtx()
	if w.stopped || baseCtx.Err() != nil {
		w.mu.Unlock()
		w.respondFollowupEphemeral(e, "This menu has expired.")
		return
	}

	if w.seq != mySeq {
		w.mu.Unlock()
		return
	}

	if page := w.Pages[next]; page != nil {
		controls := w.controlsFor(next)
		w.mu.Unlock()

		if err := w.editResponse(e, page, controls); err == nil {
			w.commitPage(next, mySeq)
		}

		return
	}

	if _, inFlight := w.loading[next]; inFlight {
		w.loading[next] = mySeq
		w.mu.Unlock()
		return
	}

	if w.loading == nil {
		w.loading = make(map[int]uint64)
	}
	w.loading[next] = mySeq
	loader := w.loader
	w.mu.Unlock()

	w.loadPage(baseCtx, e, next, loader)
}

func (w *Widget) commitPage(page int, seq uint64) {
	w.mu.Lock()
	if !w.stopped && w.seq == seq {
		w.current = page
	}
	w.mu.Unlock()
}

func (w *Widget) loadPage(
	baseCtx context.Context,
	e *events.ComponentInteractionCreate,
	next int,
	loader func(context.Context, int) (*discord.Embed, error),
) {
	loadCtx, cancel := context.WithTimeout(baseCtx, loadTimeout)
	embed, err := loader(loadCtx, next)
	cancel()

	if err == nil && embed == nil {
		err = errNilPage
	}

	if err != nil {
		w.mu.Lock()
		latestSeq := w.loading[next]
		delete(w.loading, next)
		stopped := w.stopped
		superseded := w.seq != latestSeq
		onError := w.onError
		w.mu.Unlock()

		if stopped || baseCtx.Err() != nil {
			w.respondFollowupEphemeral(e, "This menu has expired.")
			return
		}

		if onError != nil {
			onError(err)
		}

		if !superseded {
			w.respondFollowupEphemeral(e, errorMessage(err))
		}

		return
	}

	w.mu.Lock()
	latestSeq := w.loading[next]
	delete(w.loading, next)
	w.Pages[next] = embed

	if w.stopped || baseCtx.Err() != nil {
		w.mu.Unlock()
		w.respondFollowupEphemeral(e, "This menu has expired.")
		return
	}

	if w.seq != latestSeq {
		w.mu.Unlock()
		return
	}

	controls := w.controlsFor(next)
	w.mu.Unlock()

	if err := w.editResponse(e, embed, controls); err == nil {
		w.commitPage(next, latestSeq)
	}
}

func (w *Widget) respondUpdate(
	e *events.ComponentInteractionCreate,
	page *discord.Embed,
	components []discord.LayoutComponent,
) error {
	update := buildMessageUpdate(page, components)
	if w.resp.update != nil {
		return w.resp.update(e, update)
	}

	return e.UpdateMessage(update)
}

func (w *Widget) deferUpdate(e *events.ComponentInteractionCreate) error {
	if w.resp.deferUpdate != nil {
		return w.resp.deferUpdate(e)
	}

	return e.DeferUpdateMessage()
}

func (w *Widget) editResponse(
	e *events.ComponentInteractionCreate,
	page *discord.Embed,
	components []discord.LayoutComponent,
) error {
	update := buildMessageUpdate(page, components)
	if w.resp.editResponse != nil {
		return w.resp.editResponse(e, update)
	}

	if e.Client() == nil || e.Client().Rest == nil {
		return errors.New("widget: missing rest client")
	}

	_, err := e.Client().Rest.UpdateInteractionResponse(e.ApplicationID(), e.Token(), update)
	return err
}

func (w *Widget) respondEphemeral(e *events.ComponentInteractionCreate, content string) {
	if w.resp.ephemeral != nil {
		_ = w.resp.ephemeral(e, content)
		return
	}

	respondEphemeral(e, content)
}

func (w *Widget) respondFollowupEphemeral(e *events.ComponentInteractionCreate, content string) {
	if w.resp.followupEphemeral != nil {
		_ = w.resp.followupEphemeral(e, content)
		return
	}

	if e.Client() == nil || e.Client().Rest == nil {
		return
	}

	_, _ = e.Client().Rest.CreateFollowupMessage(e.ApplicationID(), e.Token(), discord.MessageCreate{
		Content: content,
		Flags:   discord.MessageFlagEphemeral,
	})
}

type Dispatcher struct {
	mu   sync.Mutex
	live map[string]*Widget
}

func NewDispatcher() *Dispatcher {
	return &Dispatcher{live: make(map[string]*Widget)}
}

// Handle routes one component interaction to its widget and answers with an
// ephemeral note when the click isn't actionable.
func (d *Dispatcher) Handle(e *events.ComponentInteractionCreate) {
	wid, action, ok := parseCustomID(e.Data.CustomID())
	if !ok {
		return
	}

	w, ok := d.lookup(wid)
	if !ok {
		respondEphemeral(e, "This menu has expired.")
		return
	}

	if e.User().ID != w.author {
		respondEphemeral(e, "These buttons aren't for you.")
		return
	}

	w.click(d, e, action)
}

func (d *Dispatcher) attach(w *Widget) {
	d.mu.Lock()
	defer d.mu.Unlock()

	d.live[w.id] = w
}

func (d *Dispatcher) detach(id string) {
	d.mu.Lock()
	defer d.mu.Unlock()

	delete(d.live, id)
}

func (d *Dispatcher) lookup(id string) (*Widget, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()

	w, ok := d.live[id]
	return w, ok
}

func customID(wid string, action Action) string {
	return customPrefix + ":" + wid + ":" + action.String()
}

func parseCustomID(id string) (string, Action, bool) {
	parts := strings.Split(id, ":")
	if len(parts) != 4 || parts[0]+":"+parts[1] != customPrefix {
		return "", 0, false
	}

	for a := ActionFirstPage; a <= ActionStop; a++ {
		if parts[3] == a.String() {
			return parts[2], a, true
		}
	}

	return "", 0, false
}

// An empty components list removes the buttons.
func buildMessageUpdate(page *discord.Embed, components []discord.LayoutComponent) discord.MessageUpdate {
	update := discord.MessageUpdate{Components: &components}
	if page != nil {
		update.Embeds = &[]discord.Embed{*page}
	}

	return update
}

// Embeds skips pages that aren't loaded.
func Embeds(pages []*discord.Embed) []discord.Embed {
	out := make([]discord.Embed, 0, len(pages))
	for _, page := range pages {
		if page != nil {
			out = append(out, *page)
		}
	}

	return out
}

func respondEphemeral(e *events.ComponentInteractionCreate, content string) {
	_ = e.CreateMessage(discord.MessageCreate{
		Content: content,
		Flags:   discord.MessageFlagEphemeral,
	})
}

type userMessager interface {
	UserMessage() string
}

func errorMessage(err error) string {
	var um userMessager
	if errors.As(err, &um) {
		if msg := um.UserMessage(); msg != "" {
			return msg
		}
	}

	return "Something went wrong."
}

func newWidgetID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}

	return hex.EncodeToString(b[:])
}
