package sender

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/VTGare/boe-tea-go/internal/spool"
	gt "github.com/VTGare/gumi/v2/gumitest"
	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/cache"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var errTestBoom = errors.New("boom")

const (
	testOwnerID snowflake.ID = 4000
	testRoleID  snowflake.ID = 5000
	testUserID  snowflake.ID = 6000
)

// discordAPI answers every request with the next queued status, then with
// 200 once the queue is empty.
type discordAPI struct {
	mu       sync.Mutex
	statuses []int
	requests []string
}

func (a *discordAPI) RoundTrip(req *http.Request) (*http.Response, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	a.requests = append(a.requests, req.Method+" "+req.URL.Path)

	if req.Body != nil {
		_, _ = io.Copy(io.Discard, req.Body)
	}

	status := http.StatusOK
	if len(a.statuses) > 0 {
		status, a.statuses = a.statuses[0], a.statuses[1:]
	}

	body := "{}"
	if status >= http.StatusBadRequest {
		body = `{"message": "error", "code": 0}`
	}

	return &http.Response{
		StatusCode: status,
		Status:     http.StatusText(status),
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    req,
	}, nil
}

func (a *discordAPI) Requests() []string {
	a.mu.Lock()
	defer a.mu.Unlock()

	return append([]string(nil), a.requests...)
}

// newTestClient caches a guild where @everyone can view, send, embed and attach,
// and the bot holds only @everyone.
func newTestClient(overwrites ...map[string]any) *bot.Client {
	c, _ := gt.NewClient()

	c.Caches.AddGuild(discord.CacheGuild{Guild: discord.Guild{ID: gt.GuildID, OwnerID: testOwnerID}})
	c.Caches.AddRole(discord.Role{
		ID:      gt.GuildID,
		GuildID: gt.GuildID,
		Permissions: discord.PermissionViewChannel | discord.PermissionSendMessages |
			discord.PermissionEmbedLinks | discord.PermissionAttachFiles,
	})
	c.Caches.AddRole(discord.Role{ID: testRoleID, GuildID: gt.GuildID, Permissions: discord.PermissionManageMessages})
	c.Caches.AddMember(discord.Member{GuildID: gt.GuildID, User: discord.User{ID: gt.BotID}})
	c.Caches.AddChannel(gt.GuildChannel(map[string]any{
		"id":                    gt.ChannelID.String(),
		"guild_id":              gt.GuildID.String(),
		"type":                  discord.ChannelTypeGuildText,
		"permission_overwrites": overwrites,
	}))

	return c
}

func denyEveryone(perms discord.Permissions) map[string]any {
	return overwriteEveryone(0, perms)
}

func overwriteEveryone(allow, deny discord.Permissions) map[string]any {
	return map[string]any{
		"id":    gt.GuildID.String(),
		"type":  0,
		"allow": strconv.FormatInt(int64(allow), 10),
		"deny":  strconv.FormatInt(int64(deny), 10),
	}
}

func newTestSender(c *bot.Client) (*DiscordSender, *discordAPI) {
	api := &discordAPI{}
	c.Rest.HTTPClient().Transport = api

	d := NewDiscordSender(context.Background(), c, nil)
	d.backoff = time.Millisecond

	return d, api
}

var _ = Describe("DiscordSender permissions", func() {
	ctx := context.Background()

	It("allows posting with view, send, and embed permissions", func() {
		d, _ := newTestSender(newTestClient())

		ok, err := d.HasChannelPerms(ctx, gt.GuildID, gt.ChannelID, SendPermissions)

		Expect(err).NotTo(HaveOccurred())
		Expect(ok).To(BeTrue())
	})

	It("requires ViewChannel in SendPermissions", func() {
		d, api := newTestSender(newTestClient(denyEveryone(discord.PermissionViewChannel)))

		ok, err := d.HasChannelPerms(ctx, gt.GuildID, gt.ChannelID, SendPermissions)
		Expect(err).NotTo(HaveOccurred())
		Expect(ok).To(BeFalse())

		_, err = d.SendComplex(ctx, gt.ChannelID, discord.MessageCreate{Embeds: []discord.Embed{{Title: "art"}}})
		Expect(err).To(MatchError(ErrSkipped))
		Expect(api.Requests()).To(BeEmpty())
	})

	It("denies posting when the channel overwrite revokes send", func() {
		d, _ := newTestSender(newTestClient(denyEveryone(discord.PermissionSendMessages)))

		ok, err := d.HasChannelPerms(ctx, gt.GuildID, gt.ChannelID, SendPermissions)

		Expect(err).NotTo(HaveOccurred())
		Expect(ok).To(BeFalse())
	})

	It("fails open on unknown channels", func() {
		d, _ := newTestSender(newTestClient())

		ok, err := d.HasChannelPerms(ctx, gt.GuildID, 1, SendPermissions)

		Expect(err).To(HaveOccurred())
		Expect(ok).To(BeTrue())
	})

	It("allows everything in DMs", func() {
		d, _ := newTestSender(newTestClient())

		ok, err := d.HasChannelPerms(ctx, 0, 1, SendPermissions)

		Expect(err).NotTo(HaveOccurred())
		Expect(ok).To(BeTrue())
	})

	It("grants channel permissions from a member role", func() {
		c := newTestClient()
		c.Caches.AddMember(discord.Member{GuildID: gt.GuildID, User: discord.User{ID: gt.BotID}, RoleIDs: []snowflake.ID{testRoleID}})
		d, _ := newTestSender(c)

		ok, err := d.HasChannelPerms(ctx, gt.GuildID, gt.ChannelID, discord.PermissionManageMessages)

		Expect(err).NotTo(HaveOccurred())
		Expect(ok).To(BeTrue())
	})

	It("denies channel permissions revoked by a channel overwrite", func() {
		c := newTestClient(denyEveryone(discord.PermissionManageMessages))
		c.Caches.AddMember(discord.Member{GuildID: gt.GuildID, User: discord.User{ID: gt.BotID}, RoleIDs: []snowflake.ID{testRoleID}})
		d, _ := newTestSender(c)

		ok, err := d.HasChannelPerms(ctx, gt.GuildID, gt.ChannelID, discord.PermissionManageMessages)

		Expect(err).NotTo(HaveOccurred())
		Expect(ok).To(BeFalse())
	})

	It("falls back to ApplicationID when client ID is not cached yet", func() {
		c, _ := gt.NewClient()
		c.Caches = cache.New(cache.WithCaches(cache.FlagsAll))
		c.Caches.AddGuild(discord.CacheGuild{Guild: discord.Guild{ID: gt.GuildID, OwnerID: testOwnerID}})
		c.Caches.AddRole(discord.Role{ID: gt.GuildID, GuildID: gt.GuildID, Permissions: discord.PermissionViewChannel})
		c.Caches.AddMember(discord.Member{GuildID: gt.GuildID, User: discord.User{ID: gt.AppID}})
		c.Caches.AddChannel(gt.GuildChannel(map[string]any{
			"id":       gt.ChannelID.String(),
			"guild_id": gt.GuildID.String(),
			"type":     discord.ChannelTypeGuildText,
		}))

		Expect(c.ID()).To(Equal(snowflake.ID(0)))

		d, _ := newTestSender(c)

		ok, err := d.HasChannelPerms(ctx, gt.GuildID, gt.ChannelID, SendPermissions)

		Expect(err).NotTo(HaveOccurred())
		Expect(ok).To(BeFalse())
	})

	Context("threads", func() {
		const (
			threadID         snowflake.ID = 3200
			uncachedParentID snowflake.ID = 3201
			orphanThreadID   snowflake.ID = 3202
		)

		addThread := func(c *bot.Client, id, parentID snowflake.ID) {
			c.Caches.AddChannel(gt.GuildChannel(map[string]any{
				"id":        id.String(),
				"guild_id":  gt.GuildID.String(),
				"parent_id": parentID.String(),
				"type":      discord.ChannelTypeGuildPublicThread,
			}))
		}

		It("allows sending in a thread when parent grants SendMessagesInThreads without SendMessages", func() {
			c := newTestClient(overwriteEveryone(discord.PermissionSendMessagesInThreads, discord.PermissionSendMessages))
			addThread(c, threadID, gt.ChannelID)
			d, api := newTestSender(c)

			ok, err := d.HasChannelPerms(ctx, gt.GuildID, gt.ChannelID, SendPermissions)
			Expect(err).NotTo(HaveOccurred())
			Expect(ok).To(BeFalse())

			ok, err = d.HasChannelPerms(ctx, gt.GuildID, threadID, SendPermissions)
			Expect(err).NotTo(HaveOccurred())
			Expect(ok).To(BeTrue())

			_, err = d.SendComplex(ctx, threadID, discord.MessageCreate{Embeds: []discord.Embed{{Title: "art"}}})
			Expect(err).NotTo(HaveOccurred())
			Expect(api.Requests()).To(Equal([]string{fmt.Sprintf("POST /api/v10/channels/%d/messages", threadID)}))
		})

		It("skips sending in a thread when parent denies SendMessagesInThreads", func() {
			c := newTestClient(denyEveryone(discord.PermissionSendMessagesInThreads))
			c.Caches.AddRole(discord.Role{
				ID:      gt.GuildID,
				GuildID: gt.GuildID,
				Permissions: discord.PermissionViewChannel | discord.PermissionSendMessages |
					discord.PermissionSendMessagesInThreads | discord.PermissionEmbedLinks,
			})
			addThread(c, threadID, gt.ChannelID)
			d, api := newTestSender(c)

			ok, err := d.HasChannelPerms(ctx, gt.GuildID, threadID, SendPermissions)
			Expect(err).NotTo(HaveOccurred())
			Expect(ok).To(BeFalse())

			_, err = d.SendComplex(ctx, threadID, discord.MessageCreate{Embeds: []discord.Embed{{Title: "art"}}})
			Expect(err).To(MatchError(ErrSkipped))
			Expect(api.Requests()).To(BeEmpty())
		})

		It("skips sending in a thread when parent denies ViewChannel", func() {
			c := newTestClient(overwriteEveryone(discord.PermissionSendMessagesInThreads, discord.PermissionViewChannel))
			addThread(c, threadID, gt.ChannelID)
			d, api := newTestSender(c)

			ok, err := d.HasChannelPerms(ctx, gt.GuildID, threadID, SendPermissions)
			Expect(err).NotTo(HaveOccurred())
			Expect(ok).To(BeFalse())

			_, err = d.SendComplex(ctx, threadID, discord.MessageCreate{Embeds: []discord.Embed{{Title: "art"}}})
			Expect(err).To(MatchError(ErrSkipped))
			Expect(api.Requests()).To(BeEmpty())
		})

		It("fails open when the thread parent channel is not cached", func() {
			c := newTestClient()
			addThread(c, orphanThreadID, uncachedParentID)
			d, _ := newTestSender(c)

			ok, err := d.HasChannelPerms(ctx, gt.GuildID, orphanThreadID, SendPermissions)
			Expect(err).To(HaveOccurred())
			Expect(ok).To(BeTrue())
		})
	})
})

var _ = Describe("DiscordSender sends", func() {
	bg := context.Background()

	It("posts messages the bot is allowed to send", func() {
		d, api := newTestSender(newTestClient())

		_, err := d.SendComplex(bg, gt.ChannelID, discord.MessageCreate{Embeds: []discord.Embed{{Title: "art"}}})

		Expect(err).NotTo(HaveOccurred())
		Expect(api.Requests()).To(Equal([]string{"POST /api/v10/channels/3000/messages"}))
	})

	It("skips sends the bot has no permission for", func() {
		d, api := newTestSender(newTestClient(denyEveryone(discord.PermissionEmbedLinks)))

		_, err := d.SendComplex(bg, gt.ChannelID, discord.MessageCreate{Embeds: []discord.Embed{{Title: "art"}}})

		Expect(err).To(MatchError(ErrSkipped))
		Expect(api.Requests()).To(BeEmpty())
	})

	It("needs attach permission for files", func() {
		d, _ := newTestSender(newTestClient(denyEveryone(discord.PermissionAttachFiles)))

		_, err := d.SendComplex(bg, gt.ChannelID, discord.MessageCreate{
			Files: []*discord.File{discord.NewFile("v.mp4", "", strings.NewReader("video"))},
		})

		Expect(err).To(MatchError(ErrSkipped))
	})

	It("retries Discord's server errors with the whole file", func() {
		c := newTestClient()
		rec := gt.Attach(c)
		d := NewDiscordSender(context.Background(), c, nil)
		d.backoff = time.Millisecond

		failing := &discordAPI{statuses: []int{http.StatusBadGateway}}
		c.Rest.HTTPClient().Transport = roundTrips(failing, rec)

		_, err := d.SendComplex(bg, gt.ChannelID, discord.MessageCreate{
			Files: []*discord.File{discord.NewFile("v.mp4", "", strings.NewReader("video"))},
		})

		Expect(err).NotTo(HaveOccurred())
		Expect(failing.Requests()).To(HaveLen(1))
		Expect(rec.Requests()).To(HaveLen(1))
		Expect(rec.Requests()[0].Files).To(HaveKeyWithValue("v.mp4", "video"))
	})

	It("gives up after a few server errors", func() {
		d, api := newTestSender(newTestClient())
		api.statuses = []int{500, 500, 500, 500, 500}

		_, err := d.SendComplex(bg, gt.ChannelID, discord.MessageCreate{Embeds: []discord.Embed{{}}})

		Expect(err).To(HaveOccurred())
		Expect(api.Requests()).To(HaveLen(4))
	})

	It("doesn't retry client errors", func() {
		d, api := newTestSender(newTestClient())
		api.statuses = []int{http.StatusForbidden}

		Expect(d.DeleteMessage(bg, gt.ChannelID, 1)).NotTo(Succeed())
		Expect(api.Requests()).To(HaveLen(1))
	})

	It("sets a nonce with enforce_nonce when the caller leaves it empty", func() {
		c := newTestClient()
		rec := gt.Attach(c)
		d := NewDiscordSender(context.Background(), c, nil)
		d.backoff = time.Millisecond

		_, err := d.SendComplex(bg, gt.ChannelID, discord.MessageCreate{Content: "hello"})

		Expect(err).NotTo(HaveOccurred())
		Expect(rec.Requests()).To(HaveLen(1))
		Expect(rec.Requests()[0].Body).To(HaveKey("nonce"))
		Expect(rec.Requests()[0].Body["nonce"]).NotTo(BeEmpty())
		Expect(rec.Requests()[0].Body).To(HaveKeyWithValue("enforce_nonce", true))
	})

	It("preserves an explicit caller nonce", func() {
		c := newTestClient()
		rec := gt.Attach(c)
		d := NewDiscordSender(context.Background(), c, nil)
		d.backoff = time.Millisecond

		_, err := d.SendComplex(bg, gt.ChannelID, discord.MessageCreate{
			Content: "hello",
			Nonce:   "caller-nonce",
		})

		Expect(err).NotTo(HaveOccurred())
		Expect(rec.Requests()).To(HaveLen(1))
		Expect(rec.Requests()[0].Body).To(HaveKeyWithValue("nonce", "caller-nonce"))
		Expect(rec.Requests()[0].Body).NotTo(HaveKey("enforce_nonce"))
	})

	It("rewinds file readers and ignores nil entries", func() {
		r := strings.NewReader("payload")
		_, err := io.ReadAll(r)
		Expect(err).NotTo(HaveOccurred())

		Expect(func() {
			rewind([]*discord.File{nil, discord.NewFile("a.txt", "", r), nil})
		}).NotTo(Panic())

		data, err := io.ReadAll(r)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(data)).To(Equal("payload"))
	})

	It("stops retrying promptly when its context is cancelled during backoff", func() {
		c := newTestClient()
		api := &discordAPI{statuses: []int{http.StatusBadGateway, http.StatusBadGateway}}
		c.Rest.HTTPClient().Transport = api

		ctx, cancel := context.WithCancel(context.Background())
		d := NewDiscordSender(ctx, c, nil)
		d.backoff = 10 * time.Second

		go func() {
			time.Sleep(20 * time.Millisecond)
			cancel()
		}()

		start := time.Now()
		_, err := d.SendComplex(bg, gt.ChannelID, discord.MessageCreate{Content: "hello"})

		Expect(err).To(HaveOccurred())
		Expect(time.Since(start)).To(BeNumerically("<", time.Second))
		Expect(api.Requests()).To(HaveLen(1))
	})

	It("stops retrying promptly when the request context is cancelled while the sender context is active", func() {
		d, api := newTestSender(newTestClient())
		api.statuses = []int{http.StatusBadGateway, http.StatusBadGateway}
		d.backoff = 10 * time.Second

		reqCtx, cancel := context.WithCancel(context.Background())
		go func() {
			time.Sleep(20 * time.Millisecond)
			cancel()
		}()

		start := time.Now()
		_, err := d.SendComplex(reqCtx, gt.ChannelID, discord.MessageCreate{Content: "hello"})

		Expect(errors.Is(err, context.Canceled)).To(BeTrue())
		Expect(time.Since(start)).To(BeNumerically("<", time.Second))
		Expect(api.Requests()).To(HaveLen(1))
	})

	It("fails immediately without sending when the request context is already cancelled", func() {
		d, api := newTestSender(newTestClient())

		reqCtx, cancel := context.WithCancel(context.Background())
		cancel()

		_, err := d.SendComplex(reqCtx, gt.ChannelID, discord.MessageCreate{Content: "hello"})

		Expect(errors.Is(err, context.Canceled)).To(BeTrue())
		Expect(api.Requests()).To(BeEmpty())
	})

	It("returns errors without panicking when client or REST client is nil", func() {
		for _, d := range []*DiscordSender{
			NewDiscordSender(context.Background(), nil, nil),
			NewDiscordSender(context.Background(), &bot.Client{}, nil),
		} {
			_, err := d.SendComplex(bg, gt.ChannelID, discord.MessageCreate{Content: "hello"})
			Expect(err).To(HaveOccurred())

			Expect(d.DeleteMessage(bg, gt.ChannelID, 1)).NotTo(Succeed())
			Expect(d.AddReaction(bg, gt.ChannelID, 1, "💖")).NotTo(Succeed())

			_, err = d.IsMember(bg, gt.GuildID, testUserID)
			Expect(err).To(HaveOccurred())
		}
	})

	It("cancels in-flight SendComplex and DeleteMessage on shutdown even with context.Background", func() {
		assertShutdownCancels := func(call func(*DiscordSender) error) {
			c := newTestClient()
			started := make(chan struct{}, 1)
			c.Rest.HTTPClient().Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
				started <- struct{}{}
				<-req.Context().Done()

				return nil, req.Context().Err()
			})

			baseCtx, cancel := context.WithCancel(context.Background())
			d := NewDiscordSender(baseCtx, c, nil)
			d.backoff = time.Millisecond

			done := make(chan error, 1)
			go func() {
				done <- call(d)
			}()

			Eventually(started, time.Second).Should(Receive())
			cancel()

			var err error
			Eventually(done, time.Second).Should(Receive(&err))
			Expect(errors.Is(err, context.Canceled)).To(BeTrue())
		}

		assertShutdownCancels(func(d *DiscordSender) error {
			_, err := d.SendComplex(context.Background(), gt.ChannelID, discord.MessageCreate{Content: "hello"})

			return err
		})

		assertShutdownCancels(func(d *DiscordSender) error {
			return d.DeleteMessage(context.Background(), gt.ChannelID, 1)
		})
	})

	It("returns status code 0 for a typed-nil rest.Error", func() {
		var typedNil *rest.Error

		Expect(statusCode(typedNil)).To(Equal(0))
		Expect(statusCode(fmt.Errorf("wrapped: %w", typedNil))).To(Equal(0))
	})
})

var _ = Describe("DiscordSender spool cleanup", func() {
	var dir string
	bg := context.Background()

	BeforeEach(func() {
		dir = GinkgoT().TempDir()
		spool.Configure(spool.Config{MaxConcurrent: 1, Dir: dir})
		DeferCleanup(func() { spool.Configure(spool.DefaultConfig()) })
	})

	expectRemoved := func(f *os.File) {
		_, statErr := f.Stat()
		Expect(errors.Is(statErr, os.ErrClosed)).To(BeTrue())

		_, osErr := os.Stat(f.Name())
		Expect(errors.Is(osErr, os.ErrNotExist)).To(BeTrue())

		entries, err := os.ReadDir(dir)
		Expect(err).NotTo(HaveOccurred())
		Expect(entries).To(BeEmpty())
	}

	It("removes spooled files when skipping due to missing attach permission", func() {
		d, api := newTestSender(newTestClient(denyEveryone(discord.PermissionAttachFiles)))

		f, err := spool.Download("sender-test-*.mp4", strings.NewReader("video"), 1024)
		Expect(err).NotTo(HaveOccurred())

		_, err = d.SendComplex(bg, gt.ChannelID, discord.MessageCreate{
			Files: []*discord.File{{Name: "v.mp4", Reader: f}},
		})

		Expect(err).To(MatchError(ErrSkipped))
		Expect(api.Requests()).To(BeEmpty())
		expectRemoved(f)
	})

	It("removes spooled files and returns an error when context is cancelled while spool slots are full", func() {
		release, err := spool.Acquire(context.Background())
		Expect(err).NotTo(HaveOccurred())
		defer release()

		c := newTestClient()
		api := &discordAPI{}
		c.Rest.HTTPClient().Transport = api

		ctx, cancel := context.WithCancel(context.Background())
		d := NewDiscordSender(ctx, c, nil)
		d.backoff = time.Millisecond

		f, err := spool.Download("sender-test-*.mp4", strings.NewReader("video"), 1024)
		Expect(err).NotTo(HaveOccurred())

		go func() {
			time.Sleep(15 * time.Millisecond)
			cancel()
		}()

		_, err = d.SendComplex(bg, gt.ChannelID, discord.MessageCreate{
			Files: []*discord.File{{Name: "v.mp4", Reader: f}},
		})

		Expect(errors.Is(err, context.Canceled)).To(BeTrue())
		Expect(api.Requests()).To(BeEmpty())
		expectRemoved(f)
	})

	It("removes spooled files when the request context is cancelled while spool slots are full", func() {
		release, err := spool.Acquire(context.Background())
		Expect(err).NotTo(HaveOccurred())
		defer release()

		d, api := newTestSender(newTestClient())

		f, err := spool.Download("sender-test-*.mp4", strings.NewReader("video"), 1024)
		Expect(err).NotTo(HaveOccurred())

		reqCtx, cancel := context.WithCancel(context.Background())
		go func() {
			time.Sleep(15 * time.Millisecond)
			cancel()
		}()

		_, err = d.SendComplex(reqCtx, gt.ChannelID, discord.MessageCreate{
			Files: []*discord.File{{Name: "v.mp4", Reader: f}},
		})

		Expect(errors.Is(err, context.Canceled)).To(BeTrue())
		Expect(api.Requests()).To(BeEmpty())
		expectRemoved(f)
	})
})

var _ = Describe("DiscordSender lookups", func() {
	ctx := context.Background()

	It("finds a cached channel's guild without asking Discord", func() {
		d, api := newTestSender(newTestClient())

		Expect(d.ChannelGuildID(ctx, gt.ChannelID)).To(Equal(gt.GuildID))
		Expect(api.Requests()).To(BeEmpty())
	})

	It("reports members that left as non-members", func() {
		d, api := newTestSender(newTestClient())
		api.statuses = []int{http.StatusNotFound}

		Expect(d.IsMember(ctx, gt.GuildID, testUserID)).To(BeFalse())
	})

	It("surfaces other member lookup errors", func() {
		d, api := newTestSender(newTestClient())
		api.statuses = []int{http.StatusForbidden}

		_, err := d.IsMember(ctx, gt.GuildID, testUserID)

		Expect(err).To(HaveOccurred())
	})
})

var _ = Describe("DiscordSender CanMemberPost and ChannelNSFW", func() {
	const (
		nsfwChanID      snowflake.ID = 3100
		deniedChanID    snowflake.ID = 3101
		uncachedChanID  snowflake.ID = 3102
		uncachedNSFWID  snowflake.ID = 3103
		missingChanID   snowflake.ID = 3104
		pubThreadID     snowflake.ID = 3105
		privThreadID    snowflake.ID = 3106
		nsfwThreadID    snowflake.ID = 3107
		sfwThreadID     snowflake.ID = 3108
		noThreadSendCh  snowflake.ID = 3109
		noThreadSendTh  snowflake.ID = 3110
		lockedThreadID  snowflake.ID = 3111
		categoryChanID  snowflake.ID = 3112
		forumChanID     snowflake.ID = 3113
		mediaChanID     snowflake.ID = 3114
		zeroParentThID  snowflake.ID = 3115
		threadModRoleID snowflake.ID = 5001
		modUserID       snowflake.ID = 6001
		threadMemberID  snowflake.ID = 6002
	)

	jsonResp := func(req *http.Request, status int, payload any) *http.Response {
		raw, err := json.Marshal(payload)
		Expect(err).NotTo(HaveOccurred())

		return &http.Response{
			StatusCode: status,
			Status:     http.StatusText(status),
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(string(raw))),
			Request:    req,
		}
	}

	newAccessSender := func() (*DiscordSender, *bot.Client, func() []string) {
		c := newTestClient()

		c.Caches.AddRole(discord.Role{
			ID:      gt.GuildID,
			GuildID: gt.GuildID,
			Permissions: discord.PermissionViewChannel | discord.PermissionSendMessages |
				discord.PermissionSendMessagesInThreads,
		})
		c.Caches.AddRole(discord.Role{
			ID:          threadModRoleID,
			GuildID:     gt.GuildID,
			Permissions: discord.PermissionManageThreads,
		})

		c.Caches.AddChannel(gt.GuildChannel(map[string]any{
			"id":       nsfwChanID.String(),
			"guild_id": gt.GuildID.String(),
			"type":     discord.ChannelTypeGuildText,
			"nsfw":     true,
		}))
		c.Caches.AddChannel(gt.GuildChannel(map[string]any{
			"id":                    deniedChanID.String(),
			"guild_id":              gt.GuildID.String(),
			"type":                  discord.ChannelTypeGuildText,
			"permission_overwrites": []map[string]any{denyEveryone(discord.PermissionSendMessages)},
		}))
		c.Caches.AddChannel(gt.GuildChannel(map[string]any{
			"id":        pubThreadID.String(),
			"guild_id":  gt.GuildID.String(),
			"parent_id": gt.ChannelID.String(),
			"type":      discord.ChannelTypeGuildPublicThread,
		}))
		c.Caches.AddChannel(gt.GuildChannel(map[string]any{
			"id":        privThreadID.String(),
			"guild_id":  gt.GuildID.String(),
			"parent_id": gt.ChannelID.String(),
			"type":      discord.ChannelTypeGuildPrivateThread,
		}))
		c.Caches.AddChannel(gt.GuildChannel(map[string]any{
			"id":        nsfwThreadID.String(),
			"guild_id":  gt.GuildID.String(),
			"parent_id": nsfwChanID.String(),
			"type":      discord.ChannelTypeGuildPublicThread,
		}))
		c.Caches.AddChannel(gt.GuildChannel(map[string]any{
			"id":        sfwThreadID.String(),
			"guild_id":  gt.GuildID.String(),
			"parent_id": gt.ChannelID.String(),
			"type":      discord.ChannelTypeGuildPublicThread,
		}))
		c.Caches.AddChannel(gt.GuildChannel(map[string]any{
			"id":                    noThreadSendCh.String(),
			"guild_id":              gt.GuildID.String(),
			"type":                  discord.ChannelTypeGuildText,
			"permission_overwrites": []map[string]any{denyEveryone(discord.PermissionSendMessagesInThreads)},
		}))
		c.Caches.AddChannel(gt.GuildChannel(map[string]any{
			"id":        noThreadSendTh.String(),
			"guild_id":  gt.GuildID.String(),
			"parent_id": noThreadSendCh.String(),
			"type":      discord.ChannelTypeGuildPublicThread,
		}))
		c.Caches.AddChannel(gt.GuildChannel(map[string]any{
			"id":              lockedThreadID.String(),
			"guild_id":        gt.GuildID.String(),
			"parent_id":       gt.ChannelID.String(),
			"type":            discord.ChannelTypeGuildPublicThread,
			"thread_metadata": map[string]any{"locked": true},
		}))
		c.Caches.AddChannel(gt.GuildChannel(map[string]any{
			"id":       categoryChanID.String(),
			"guild_id": gt.GuildID.String(),
			"type":     discord.ChannelTypeGuildCategory,
		}))
		c.Caches.AddChannel(gt.GuildChannel(map[string]any{
			"id":       forumChanID.String(),
			"guild_id": gt.GuildID.String(),
			"type":     discord.ChannelTypeGuildForum,
		}))
		c.Caches.AddChannel(gt.GuildChannel(map[string]any{
			"id":       mediaChanID.String(),
			"guild_id": gt.GuildID.String(),
			"type":     discord.ChannelTypeGuildMedia,
		}))
		c.Caches.AddChannel(gt.GuildChannel(map[string]any{
			"id":       zeroParentThID.String(),
			"guild_id": gt.GuildID.String(),
			"type":     discord.ChannelTypeGuildPublicThread,
		}))

		var (
			mu       sync.Mutex
			requests []string
		)
		c.Rest.HTTPClient().Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
			mu.Lock()
			requests = append(requests, req.Method+" "+req.URL.Path)
			mu.Unlock()

			switch req.URL.Path {
			case fmt.Sprintf("/api/v10/guilds/%d/members/%d", gt.GuildID, testUserID):
				return jsonResp(req, http.StatusOK, map[string]any{
					"user":      map[string]any{"id": testUserID.String(), "username": "regular"},
					"roles":     []string{},
					"joined_at": gt.Timestamp,
				}), nil
			case fmt.Sprintf("/api/v10/guilds/%d/members/%d", gt.GuildID, modUserID):
				return jsonResp(req, http.StatusOK, map[string]any{
					"user":      map[string]any{"id": modUserID.String(), "username": "mod"},
					"roles":     []string{threadModRoleID.String()},
					"joined_at": gt.Timestamp,
				}), nil
			case fmt.Sprintf("/api/v10/guilds/%d/members/%d", gt.GuildID, threadMemberID):
				return jsonResp(req, http.StatusOK, map[string]any{
					"user":      map[string]any{"id": threadMemberID.String(), "username": "member"},
					"roles":     []string{},
					"joined_at": gt.Timestamp,
				}), nil
			case fmt.Sprintf("/api/v10/channels/%d", uncachedChanID):
				return jsonResp(req, http.StatusOK, map[string]any{
					"id":       uncachedChanID.String(),
					"guild_id": gt.GuildID.String(),
					"type":     discord.ChannelTypeGuildText,
				}), nil
			case fmt.Sprintf("/api/v10/channels/%d", uncachedNSFWID):
				return jsonResp(req, http.StatusOK, map[string]any{
					"id":       uncachedNSFWID.String(),
					"guild_id": gt.GuildID.String(),
					"type":     discord.ChannelTypeGuildText,
					"nsfw":     true,
				}), nil
			case fmt.Sprintf("/api/v10/channels/%d/thread-members/%d", privThreadID, threadMemberID):
				return jsonResp(req, http.StatusOK, map[string]any{
					"id":             privThreadID.String(),
					"user_id":        threadMemberID.String(),
					"join_timestamp": gt.Timestamp,
				}), nil
			default:
				return jsonResp(req, http.StatusNotFound, map[string]any{"code": 10003, "message": "Not Found"}), nil
			}
		})

		d := NewDiscordSender(context.Background(), c, nil)
		d.backoff = time.Millisecond

		getRequests := func() []string {
			mu.Lock()
			defer mu.Unlock()

			return append([]string(nil), requests...)
		}

		return d, c, getRequests
	}

	ctx := context.Background()

	It("allows posting in regular channels when member has view and send permissions", func() {
		d, _, _ := newAccessSender()

		Expect(d.CanMemberPost(ctx, gt.ChannelID, testUserID)).To(BeTrue())
		Expect(d.CanMemberPost(ctx, deniedChanID, testUserID)).To(BeFalse())
	})

	It("resolves uncached channels via REST and denies unknown channels", func() {
		d, _, _ := newAccessSender()

		Expect(d.CanMemberPost(ctx, uncachedChanID, testUserID)).To(BeTrue())
		Expect(d.CanMemberPost(ctx, missingChanID, testUserID)).To(BeFalse())
	})

	It("checks SendMessagesInThreads on the parent channel for threads", func() {
		d, _, _ := newAccessSender()

		Expect(d.CanMemberPost(ctx, pubThreadID, testUserID)).To(BeTrue())
		Expect(d.CanMemberPost(ctx, noThreadSendTh, testUserID)).To(BeFalse())
	})

	It("enforces private thread membership unless member has ManageThreads", func() {
		d, _, _ := newAccessSender()

		Expect(d.CanMemberPost(ctx, privThreadID, testUserID)).To(BeFalse())
		Expect(d.CanMemberPost(ctx, privThreadID, threadMemberID)).To(BeTrue())
		Expect(d.CanMemberPost(ctx, privThreadID, modUserID)).To(BeTrue())
	})

	It("requires ManageThreads to post in locked threads", func() {
		d, _, _ := newAccessSender()

		Expect(d.CanMemberPost(ctx, lockedThreadID, testUserID)).To(BeFalse())
		Expect(d.CanMemberPost(ctx, lockedThreadID, modUserID)).To(BeTrue())
	})

	It("denies posting in non-messageable channels", func() {
		d, _, _ := newAccessSender()

		Expect(d.CanMemberPost(ctx, categoryChanID, testUserID)).To(BeFalse())
		Expect(d.CanMemberPost(ctx, forumChanID, testUserID)).To(BeFalse())
		Expect(d.CanMemberPost(ctx, mediaChanID, testUserID)).To(BeFalse())
	})

	It("rejects threads with a zero parent ID without issuing REST GET /channels/0", func() {
		d, _, getRequests := newAccessSender()

		Expect(d.CanMemberPost(ctx, zeroParentThID, testUserID)).To(BeFalse())
		Expect(d.ChannelNSFW(ctx, zeroParentThID)).To(BeFalse())

		ok, err := d.HasChannelPerms(ctx, gt.GuildID, zeroParentThID, SendPermissions)
		Expect(err).To(HaveOccurred())
		Expect(ok).To(BeTrue())

		Expect(getRequests()).To(BeEmpty())
	})

	It("detects NSFW channels and threads inheriting from NSFW parents", func() {
		d, _, _ := newAccessSender()

		Expect(d.ChannelNSFW(ctx, nsfwChanID)).To(BeTrue())
		Expect(d.ChannelNSFW(ctx, gt.ChannelID)).To(BeFalse())
		Expect(d.ChannelNSFW(ctx, nsfwThreadID)).To(BeTrue())
		Expect(d.ChannelNSFW(ctx, sfwThreadID)).To(BeFalse())
		Expect(d.ChannelNSFW(ctx, uncachedNSFWID)).To(BeTrue())
		Expect(d.ChannelNSFW(ctx, missingChanID)).To(BeFalse())
	})
})

// roundTrips sends each request to first until its queue is used up, then
// to second.
func roundTrips(first *discordAPI, second http.RoundTripper) http.RoundTripper {
	return roundTripFunc(func(req *http.Request) (*http.Response, error) {
		first.mu.Lock()
		pending := len(first.statuses) > 0
		first.mu.Unlock()

		if pending {
			return first.RoundTrip(req)
		}

		return second.RoundTrip(req)
	})
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

var _ = Describe("FakeSender", func() {
	var fake *FakeSender
	ctx := context.Background()

	BeforeEach(func() {
		fake = NewFake()
	})

	It("defaults to allowing every permission check and honors DeniedPerms", func() {
		ok, err := fake.HasChannelPerms(ctx, 1, 2, SendPermissions)

		Expect(err).NotTo(HaveOccurred())
		Expect(ok).To(BeTrue())

		fake.DeniedPerms = discord.PermissionManageMessages
		ok, err = fake.HasChannelPerms(ctx, 1, 2, discord.PermissionManageMessages)

		Expect(err).NotTo(HaveOccurred())
		Expect(ok).To(BeFalse())

		ok, err = fake.HasChannelPerms(ctx, 1, 2, SendPermissions)
		Expect(err).NotTo(HaveOccurred())
		Expect(ok).To(BeTrue())
	})

	It("records sends with incrementing message IDs", func() {
		first, err := fake.SendComplex(ctx, 2, discord.MessageCreate{Content: "one"})

		Expect(err).NotTo(HaveOccurred())
		Expect(first.ID).NotTo(BeZero())

		second, err := fake.SendComplex(ctx, 2, discord.MessageCreate{Embeds: []discord.Embed{{Title: "two"}}})

		Expect(err).NotTo(HaveOccurred())
		Expect(second.ID).NotTo(Equal(first.ID))

		Expect(fake.Complex).To(HaveLen(2))
		Expect(fake.Complex[0].Message.Content).To(Equal("one"))
		Expect(fake.Complex[1].Message.Embeds[0].Title).To(Equal("two"))
	})

	It("skips sends when configured to skip", func() {
		fake.Skip = true

		_, err := fake.SendComplex(ctx, 2, discord.MessageCreate{})

		Expect(err).To(MatchError(ErrSkipped))
		Expect(fake.Complex).To(BeEmpty())
	})

	It("surfaces send errors to the caller", func() {
		fake.SendErr = errTestBoom

		_, err := fake.SendComplex(ctx, 2, discord.MessageCreate{})

		Expect(err).To(MatchError(errTestBoom))
	})

	It("records deletes, reactions, and expired messages", func() {
		Expect(fake.DeleteMessage(ctx, 2, 3)).To(Succeed())
		Expect(fake.AddReaction(ctx, 2, 3, "💖")).To(Succeed())

		fake.Expire(&discord.Message{ID: 3})

		Expect(fake.Deleted).To(HaveLen(1))
		Expect(fake.Reactions).To(HaveLen(1))
		Expect(fake.Reactions[0].Emoji).To(Equal("💖"))
		Expect(fake.Expired).To(HaveLen(1))
	})

	It("honors per-message delete and reaction errors before global fallbacks", func() {
		errSpecific := errors.New("specific")
		fake.DeleteErr = errTestBoom
		fake.DeleteErrByMsg = map[snowflake.ID]error{10: errSpecific}
		fake.ReactErr = errTestBoom
		fake.ReactErrByMsg = map[snowflake.ID]error{20: errSpecific}

		Expect(fake.DeleteMessage(ctx, 2, 10)).To(MatchError(errSpecific))
		Expect(fake.DeleteMessage(ctx, 2, 11)).To(MatchError(errTestBoom))
		Expect(fake.AddReaction(ctx, 2, 20, "💖")).To(MatchError(errSpecific))
		Expect(fake.AddReaction(ctx, 2, 21, "💖")).To(MatchError(errTestBoom))
	})

	It("answers channel guilds and membership", func() {
		fake.ChannelGuilds = map[snowflake.ID]snowflake.ID{2: 1}
		fake.Members = map[MemberKey]bool{{GuildID: 1, UserID: testUserID}: true}

		Expect(fake.ChannelGuildID(ctx, 2)).To(Equal(snowflake.ID(1)))
		Expect(fake.IsMember(ctx, 1, testUserID)).To(BeTrue())
		Expect(fake.IsMember(ctx, 1, testOwnerID)).To(BeFalse())
	})

	It("reports unknown channels and surfaces read errors", func() {
		_, err := fake.ChannelGuildID(ctx, 9)

		Expect(err).To(HaveOccurred())

		fake.MemberErr = errTestBoom

		_, err = fake.IsMember(ctx, 1, testUserID)

		Expect(err).To(MatchError(errTestBoom))
	})

	It("honors DeniedPost and NSFWChannels", func() {
		fake.ChannelGuilds = map[snowflake.ID]snowflake.ID{2: 1}
		fake.Members = map[MemberKey]bool{{GuildID: 1, UserID: testUserID}: true}

		Expect(fake.CanMemberPost(ctx, 2, testUserID)).To(BeTrue())

		fake.DeniedPost = map[ChannelMemberKey]bool{{ChannelID: 2, UserID: testUserID}: true}
		Expect(fake.CanMemberPost(ctx, 2, testUserID)).To(BeFalse())

		Expect(fake.ChannelNSFW(ctx, 2)).To(BeFalse())
		fake.NSFWChannels = map[snowflake.ID]bool{2: true}
		Expect(fake.ChannelNSFW(ctx, 2)).To(BeTrue())
	})
})
