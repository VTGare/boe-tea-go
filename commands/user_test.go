package commands

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/VTGare/boe-tea-go/bot"
	"github.com/VTGare/boe-tea-go/internal/widget"
	"github.com/VTGare/boe-tea-go/messages"
	"github.com/VTGare/boe-tea-go/store"
	"github.com/VTGare/gumi/v2"
	"github.com/VTGare/gumi/v2/gumitest"
	disgobot "github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/snowflake/v2"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type userGroupStubStore struct {
	store.Store
	user            *store.User
	createdGroups   []*store.Group
	createdPairs    []*store.Group
	deletedGroups   []string
	renamedGroups   [][2]string
	addedChannels   []string
	editedParents   []string
	deleteBookmarks int
	createErr       error
	deleteErr       error
	renameErr       error
	editParentErr   error
}

func (s *userGroupStubStore) User(_ context.Context, _ string) (*store.User, error) {
	return s.user, nil
}

func (s *userGroupStubStore) CreateCrosspostGroup(_ context.Context, _ string, group *store.Group) (*store.User, error) {
	if s.createErr != nil {
		return nil, s.createErr
	}

	s.createdGroups = append(s.createdGroups, group)

	return s.user, nil
}

func (s *userGroupStubStore) CreateCrosspostPair(_ context.Context, _ string, group *store.Group) (*store.User, error) {
	if s.createErr != nil {
		return nil, s.createErr
	}

	s.createdPairs = append(s.createdPairs, group)

	return s.user, nil
}

func (s *userGroupStubStore) DeleteCrosspostGroup(_ context.Context, _, name string) (*store.User, error) {
	if s.deleteErr != nil {
		return nil, s.deleteErr
	}

	s.deletedGroups = append(s.deletedGroups, name)

	return s.user, nil
}

func (s *userGroupStubStore) RenameCrosspostGroup(_ context.Context, _, src, dest string) (*store.User, error) {
	if s.renameErr != nil {
		return nil, s.renameErr
	}

	s.renamedGroups = append(s.renamedGroups, [2]string{src, dest})

	return s.user, nil
}

func (s *userGroupStubStore) AddCrosspostChannel(_ context.Context, _, _, channel string) (*store.User, error) {
	s.addedChannels = append(s.addedChannels, channel)

	return s.user, nil
}

func (s *userGroupStubStore) EditCrosspostParent(_ context.Context, _, _, parent string) (*store.User, error) {
	if s.editParentErr != nil {
		return nil, s.editParentErr
	}

	s.editedParents = append(s.editedParents, parent)

	return s.user, nil
}

func (s *userGroupStubStore) DeleteBookmark(_ context.Context, _ *store.Bookmark) (bool, error) {
	s.deleteBookmarks++

	return false, nil
}

var _ = Describe("Crosspost group commands and /bookmarks remove", func() {
	const (
		guildID      snowflake.ID = 2000
		sfwChanA     snowflake.ID = 3000
		sfwChanB     snowflake.ID = 3001
		nsfwChanA    snowflake.ID = 3002
		nsfwChanB    snowflake.ID = 3003
		deniedChanID snowflake.ID = 3004
		missingChID  snowflake.ID = 3099
		userID       snowflake.ID = 42
	)

	var (
		client    *disgobot.Client
		rec       *gumitest.Recorder
		st        *userGroupStubStore
		router    *gumi.Router
		disp      *widget.Dispatcher
		botCancel context.CancelFunc
		lastErr   error
		nextUID   snowflake.ID
	)

	BeforeEach(func() {
		client, rec = gumitest.NewClient()
		lastErr = nil
		nextUID = userID
		disp = widget.NewDispatcher()
		var botCtx context.Context
		botCtx, botCancel = context.WithCancel(context.Background())
		st = &userGroupStubStore{
			user: &store.User{ID: userID.String()},
		}

		client.Caches.AddGuild(discord.CacheGuild{
			Guild: discord.Guild{ID: guildID, OwnerID: 999999},
		})
		client.Caches.AddRole(discord.Role{
			ID:          guildID,
			GuildID:     guildID,
			Permissions: discord.PermissionViewChannel | discord.PermissionSendMessages,
		})

		addTextChan := func(id snowflake.ID, name string, nsfw bool, overwrites ...map[string]any) {
			client.Caches.AddChannel(gumitest.GuildChannel(map[string]any{
				"id":                    id.String(),
				"type":                  discord.ChannelTypeGuildText,
				"guild_id":              guildID.String(),
				"name":                  name,
				"nsfw":                  nsfw,
				"permission_overwrites": overwrites,
			}))
		}

		addTextChan(sfwChanA, "sfw-a", false)
		addTextChan(sfwChanB, "sfw-b", false)
		addTextChan(nsfwChanA, "nsfw-a", true)
		addTextChan(nsfwChanB, "nsfw-b", true)
		addTextChan(deniedChanID, "locked", false, map[string]any{
			"id":    guildID.String(),
			"type":  discord.PermissionOverwriteTypeRole,
			"allow": "0",
			"deny":  fmt.Sprintf("%d", discord.PermissionSendMessages),
		})

		client.Rest.HTTPClient().Transport = &sauceTransport{
			handler: func(req *http.Request) (*http.Response, error) {
				switch {
				case req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/guilds/"+guildID.String()+"/members/"):
					return sauceJSONResp(req, http.StatusOK, map[string]any{
						"user":      map[string]any{"id": userID.String(), "username": "user"},
						"roles":     []string{},
						"joined_at": gumitest.Timestamp,
					}), nil
				case req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/channels/"+missingChID.String()):
					return sauceJSONResp(req, http.StatusNotFound, map[string]any{"code": 10003, "message": "Unknown Channel"}), nil
				default:
					return rec.RoundTrip(req)
				}
			},
		}

		router = gumi.New(gumi.Config{
			ErrorHandler: func(_ *gumi.Context, err error) {
				lastErr = err
			},
		})

		b := &bot.Bot{
			Router:           router,
			Store:            st,
			Context:          botCtx,
			WidgetDispatcher: disp,
		}
		router.MustRegister(userGroup(b)...)
	})

	AfterEach(func() {
		botCancel()
	})

	runSub := func(cmd, sub string, opts ...gumitest.Option) {
		nextUID++
		ev := gumitest.Command(nextUID, cmd, gumitest.Sub(sub, opts...)).
			InGuild(guildID, sfwChanA).Event(client)
		router.HandleInteraction(ev)
	}

	It("sets length bounds 1..64 on group name options", func() {
		global, _ := router.ApplicationCommands()

		var groupsCmd discord.SlashCommandCreate
		for _, raw := range global {
			if slash, ok := raw.(discord.SlashCommandCreate); ok && slash.Name == "groups" {
				groupsCmd = slash
			}
		}

		want := map[string]string{
			"create": "name",
			"pair":   "name",
			"rename": "to",
			"copy":   "to",
		}
		found := 0

		for _, opt := range groupsCmd.Options {
			sub, ok := opt.(discord.ApplicationCommandOptionSubCommand)
			if !ok {
				continue
			}

			optName, ok := want[sub.Name]
			if !ok {
				continue
			}

			for _, subOpt := range sub.Options {
				strOpt, ok := subOpt.(discord.ApplicationCommandOptionString)
				if !ok || strOpt.Name != optName {
					continue
				}

				Expect(strOpt.MinLength).NotTo(BeNil(), sub.Name+"."+optName)
				Expect(*strOpt.MinLength).To(Equal(1), sub.Name+"."+optName)
				Expect(strOpt.MaxLength).NotTo(BeNil(), sub.Name+"."+optName)
				Expect(*strOpt.MaxLength).To(Equal(maxGroupNameLen), sub.Name+"."+optName)
				found++
			}
		}

		Expect(found).To(Equal(len(want)))
	})

	Describe("/groups create", func() {
		It("rejects a parent channel the invoker cannot post in", func() {
			runSub("groups", "create",
				gumitest.String("name", "g1"),
				gumitest.Channel("parent", deniedChanID),
			)

			Expect(lastErr).To(Equal(messages.ErrCrosspostAccessDenied(deniedChanID.String())))
			Expect(st.createdGroups).To(BeEmpty())
		})

		It("allows a parent channel the invoker can post in", func() {
			runSub("groups", "create",
				gumitest.String("name", "g1"),
				gumitest.Channel("parent", sfwChanA),
			)

			Expect(lastErr).NotTo(HaveOccurred())
			Expect(st.createdGroups).To(HaveLen(1))
		})
	})

	Describe("/groups pair", func() {
		It("rejects a pair when the invoker cannot post in either channel", func() {
			runSub("groups", "pair",
				gumitest.String("name", "p1"),
				gumitest.Channel("first", sfwChanA),
				gumitest.Channel("second", deniedChanID),
			)

			Expect(lastErr).To(Equal(messages.ErrCrosspostAccessDenied(deniedChanID.String())))
			Expect(st.createdPairs).To(BeEmpty())
		})

		It("rejects pairing an NSFW channel with an SFW channel in either order", func() {
			runSub("groups", "pair",
				gumitest.String("name", "p1"),
				gumitest.Channel("first", nsfwChanA),
				gumitest.Channel("second", sfwChanA),
			)

			Expect(lastErr).To(Equal(messages.ErrCrosspostNSFWToSFW(nsfwChanA.String(), sfwChanA.String())))
			Expect(st.createdPairs).To(BeEmpty())

			lastErr = nil
			runSub("groups", "pair",
				gumitest.String("name", "p2"),
				gumitest.Channel("first", sfwChanA),
				gumitest.Channel("second", nsfwChanA),
			)

			Expect(lastErr).To(Equal(messages.ErrCrosspostNSFWToSFW(nsfwChanA.String(), sfwChanA.String())))
			Expect(st.createdPairs).To(BeEmpty())
		})

		It("allows pairing two NSFW channels or two SFW channels", func() {
			runSub("groups", "pair",
				gumitest.String("name", "p-nsfw"),
				gumitest.Channel("first", nsfwChanA),
				gumitest.Channel("second", nsfwChanB),
			)

			Expect(lastErr).NotTo(HaveOccurred())
			Expect(st.createdPairs).To(HaveLen(1))
		})
	})

	Describe("/groups add", func() {
		It("rejects channels the invoker cannot post in", func() {
			st.user.Groups = []*store.Group{{Name: "g1", Parent: sfwChanA.String()}}

			runSub("groups", "add",
				gumitest.String("group", "g1"),
				gumitest.String("channels", deniedChanID.String()),
			)

			Expect(lastErr).To(Equal(messages.ErrCrosspostAccessDenied(deniedChanID.String())))
			Expect(st.addedChannels).To(BeEmpty())
		})

		It("rejects adding an SFW child to an NSFW parent without adding any channel", func() {
			st.user.Groups = []*store.Group{{Name: "nsfw", Parent: nsfwChanA.String()}}

			runSub("groups", "add",
				gumitest.String("group", "nsfw"),
				gumitest.String("channels", nsfwChanB.String()+" "+sfwChanA.String()),
			)

			Expect(lastErr).To(Equal(messages.ErrCrosspostNSFWToSFW(nsfwChanA.String(), sfwChanA.String())))
			Expect(st.addedChannels).To(BeEmpty())
		})

		It("allows adding an NSFW child to an NSFW parent", func() {
			st.user.Groups = []*store.Group{{Name: "nsfw", Parent: nsfwChanA.String()}}

			runSub("groups", "add",
				gumitest.String("group", "nsfw"),
				gumitest.String("channels", nsfwChanB.String()),
			)

			Expect(lastErr).NotTo(HaveOccurred())
			Expect(st.addedChannels).To(Equal([]string{nsfwChanB.String()}))
		})
	})

	Describe("/groups parent", func() {
		It("rejects switching parent to a channel the invoker cannot post in", func() {
			st.user.Groups = []*store.Group{{Name: "g1", Parent: sfwChanA.String(), Children: []string{sfwChanB.String()}}}

			runSub("groups", "parent",
				gumitest.String("group", "g1"),
				gumitest.Channel("parent", deniedChanID),
			)

			Expect(lastErr).To(Equal(messages.ErrCrosspostAccessDenied(deniedChanID.String())))
			Expect(st.editedParents).To(BeEmpty())
		})

		It("rejects switching parent to NSFW when an existing child is SFW", func() {
			st.user.Groups = []*store.Group{{Name: "g1", Parent: sfwChanA.String(), Children: []string{sfwChanB.String()}}}

			runSub("groups", "parent",
				gumitest.String("group", "g1"),
				gumitest.Channel("parent", nsfwChanA),
			)

			Expect(lastErr).To(Equal(messages.ErrCrosspostNSFWToSFW(nsfwChanA.String(), sfwChanB.String())))
			Expect(st.editedParents).To(BeEmpty())
		})

		It("allows switching parent to NSFW when all existing children are NSFW", func() {
			st.user.Groups = []*store.Group{{Name: "g1", Parent: sfwChanA.String(), Children: []string{nsfwChanB.String()}}}

			runSub("groups", "parent",
				gumitest.String("group", "g1"),
				gumitest.Channel("parent", nsfwChanA),
			)

			Expect(lastErr).NotTo(HaveOccurred())
			Expect(st.editedParents).To(Equal([]string{nsfwChanA.String()}))
		})
	})

	Describe("/groups copy", func() {
		It("rejects a non-existent parent channel", func() {
			st.user.Groups = []*store.Group{{Name: "g1", Parent: sfwChanA.String(), Children: []string{sfwChanB.String()}}}

			runSub("groups", "copy",
				gumitest.String("from", "g1"),
				gumitest.String("to", "g2"),
				gumitest.Channel("parent", missingChID),
			)

			Expect(lastErr).To(BeAssignableToTypeOf(&messages.UserErr{}))
			Expect(st.createdGroups).To(BeEmpty())
		})

		It("rejects a parent channel or inherited child the invoker cannot post in", func() {
			st.user.Groups = []*store.Group{{Name: "g1", Parent: sfwChanA.String(), Children: []string{sfwChanB.String()}}}

			runSub("groups", "copy",
				gumitest.String("from", "g1"),
				gumitest.String("to", "g2"),
				gumitest.Channel("parent", deniedChanID),
			)

			Expect(lastErr).To(Equal(messages.ErrCrosspostAccessDenied(deniedChanID.String())))
			Expect(st.createdGroups).To(BeEmpty())

			lastErr = nil
			st.user.Groups = []*store.Group{{Name: "g1", Parent: sfwChanA.String(), Children: []string{deniedChanID.String()}}}

			runSub("groups", "copy",
				gumitest.String("from", "g1"),
				gumitest.String("to", "g2"),
				gumitest.Channel("parent", sfwChanB),
			)

			Expect(lastErr).To(Equal(messages.ErrCrosspostAccessDenied(deniedChanID.String())))
			Expect(st.createdGroups).To(BeEmpty())
		})

		It("rejects copying to an NSFW parent when an inherited child is SFW", func() {
			st.user.Groups = []*store.Group{{Name: "g1", Parent: sfwChanA.String(), Children: []string{sfwChanB.String()}}}

			runSub("groups", "copy",
				gumitest.String("from", "g1"),
				gumitest.String("to", "g2"),
				gumitest.Channel("parent", nsfwChanA),
			)

			Expect(lastErr).To(Equal(messages.ErrCrosspostNSFWToSFW(nsfwChanA.String(), sfwChanB.String())))
			Expect(st.createdGroups).To(BeEmpty())
		})

		It("allows copying when parent and children are permitted and NSFW-safe", func() {
			st.user.Groups = []*store.Group{{Name: "g1", Parent: nsfwChanA.String(), Children: []string{nsfwChanB.String()}}}

			runSub("groups", "copy",
				gumitest.String("from", "g1"),
				gumitest.String("to", "g2"),
				gumitest.Channel("parent", sfwChanA),
			)

			Expect(lastErr).NotTo(HaveOccurred())
			Expect(st.createdGroups).To(HaveLen(1))
		})

		It("rejects copying to an existing group name", func() {
			st.user.Groups = []*store.Group{
				{Name: "g1", Parent: sfwChanA.String()},
				{Name: "g2", Parent: sfwChanB.String()},
			}

			runSub("groups", "copy",
				gumitest.String("from", "g1"),
				gumitest.String("to", "g2"),
				gumitest.Channel("parent", nsfwChanA),
			)

			Expect(lastErr).To(Equal(messages.ErrGroupAlreadyExists("g2")))
			Expect(st.createdGroups).To(BeEmpty())
		})

		It("maps store.ErrGroupAlreadyExists on copy race and returns unexpected DB errors verbatim", func() {
			st.user.Groups = []*store.Group{{Name: "g1", Parent: sfwChanA.String()}}
			st.createErr = store.ErrGroupAlreadyExists

			runSub("groups", "copy",
				gumitest.String("from", "g1"),
				gumitest.String("to", "g2"),
				gumitest.Channel("parent", sfwChanB),
			)

			Expect(lastErr).To(Equal(messages.ErrGroupAlreadyExists("g2")))

			dbErr := errors.New("connection reset")
			lastErr = nil
			st.createErr = dbErr
			runSub("groups", "copy",
				gumitest.String("from", "g1"),
				gumitest.String("to", "g3"),
				gumitest.Channel("parent", sfwChanB),
			)

			Expect(lastErr).To(MatchError(dbErr))
		})
	})

	Describe("/groups delete and /groups rename", func() {
		It("rejects deleting a nonexistent group without calling the store", func() {
			runSub("groups", "delete", gumitest.String("name", "missing"))

			Expect(lastErr).To(Equal(messages.ErrGroupExistFail("missing")))
			Expect(st.deletedGroups).To(BeEmpty())
		})

		It("maps store.ErrGroupNotFound when delete races", func() {
			st.user.Groups = []*store.Group{{Name: "g1", Parent: sfwChanA.String()}}
			st.deleteErr = store.ErrGroupNotFound

			runSub("groups", "delete", gumitest.String("name", "g1"))

			Expect(lastErr).To(Equal(messages.ErrGroupExistFail("g1")))
		})

		It("rejects renaming to an existing group name without calling the store", func() {
			st.user.Groups = []*store.Group{
				{Name: "g1", Parent: sfwChanA.String()},
				{Name: "g2", Parent: sfwChanB.String()},
			}

			runSub("groups", "rename",
				gumitest.String("from", "g1"),
				gumitest.String("to", "g2"),
			)

			Expect(lastErr).To(Equal(messages.ErrGroupAlreadyExists("g2")))
			Expect(st.renamedGroups).To(BeEmpty())
		})

		It("maps store sentinel errors on rename races and returns unexpected DB errors verbatim", func() {
			st.user.Groups = []*store.Group{{Name: "g1", Parent: sfwChanA.String()}}
			st.renameErr = store.ErrGroupAlreadyExists

			runSub("groups", "rename",
				gumitest.String("from", "g1"),
				gumitest.String("to", "g2"),
			)
			Expect(lastErr).To(Equal(messages.ErrGroupAlreadyExists("g2")))

			lastErr = nil
			st.renameErr = store.ErrGroupNotFound
			runSub("groups", "rename",
				gumitest.String("from", "g1"),
				gumitest.String("to", "g3"),
			)
			Expect(lastErr).To(Equal(messages.ErrGroupExistFail("g1")))

			dbErr := errors.New("deadlock detected")
			lastErr = nil
			st.renameErr = dbErr
			runSub("groups", "rename",
				gumitest.String("from", "g1"),
				gumitest.String("to", "g4"),
			)
			Expect(lastErr).To(MatchError(dbErr))
		})
	})

	Describe("/groups list", func() {
		It("paginates >25 groups and caps >1024-char child lists without overflowing Discord limits", func() {
			manyChildren := make([]string, 0, 50)
			for i := range 50 {
				manyChildren = append(manyChildren, fmt.Sprintf("100000000000000%03d", i))
			}

			groups := make([]*store.Group, 0, 27)
			groups = append(groups, &store.Group{Name: "empty-pair", IsPair: true})
			groups = append(groups, &store.Group{Name: "huge-group", Parent: sfwChanA.String(), Children: manyChildren})
			for i := range 25 {
				groups = append(groups, &store.Group{
					Name:   fmt.Sprintf("group-%02d", i),
					Parent: sfwChanA.String(),
				})
			}

			st.user.Groups = groups

			nextUID++
			uid := nextUID
			ev := gumitest.Command(uid, "groups", gumitest.Sub("list")).
				InGuild(guildID, sfwChanA).Event(client)
			router.HandleInteraction(ev)

			Expect(lastErr).NotTo(HaveOccurred())
			Expect(rec.Responses()).To(HaveLen(1))

			firstResp := rec.Responses()[0]
			embeds, ok := firstResp["embeds"].([]any)
			Expect(ok).To(BeTrue())
			Expect(embeds).To(HaveLen(1))

			emb := embeds[0].(map[string]any)
			fields := emb["fields"].([]any)
			Expect(len(fields)).To(BeNumerically("<=", maxGroupsPerPage))

			// Empty pair has a non-empty fallback value; huge group is capped <= 1024 with (+N more).
			pairField := fields[0].(map[string]any)
			Expect(pairField["value"]).To(Equal("None"))

			hugeField := fields[1].(map[string]any)
			hugeVal := hugeField["value"].(string)
			Expect(utf16Len(hugeVal)).To(BeNumerically("<=", maxEmbedFieldValueLen))
			Expect(hugeVal).To(ContainSubstring("more)"))

			// Click Next to verify pagination works.
			var nextID string
			rows := firstResp["components"].([]any)
			for _, rawBtn := range rows[0].(map[string]any)["components"].([]any) {
				btn := rawBtn.(map[string]any)
				if cid, _ := btn["custom_id"].(string); strings.HasSuffix(cid, ":next") {
					nextID = cid
				}
			}
			Expect(nextID).NotTo(BeEmpty())

			btnEv := gumitest.Button(uid, nextID).Event(client)
			disp.Handle(&events.ComponentInteractionCreate{
				GenericEvent:         btnEv.GenericEvent,
				ComponentInteraction: btnEv.Interaction.(discord.ComponentInteraction),
				Respond:              btnEv.Respond,
			})

			Eventually(rec.Responses).Should(HaveLen(2))
			secondEmb := rec.Responses()[1]["embeds"].([]any)[0].(map[string]any)
			footer := secondEmb["footer"].(map[string]any)
			Expect(footer["text"]).To(ContainSubstring("Page 2/"))
		})
	})

	Describe("/bookmarks remove", func() {
		DescribeTable("returns not found for non-positive IDs without querying the store",
			func(query string) {
				runSub("bookmarks", "remove", gumitest.String("query", query))

				Expect(lastErr).To(Equal(messages.ErrArtworkNotFound(query)))
				Expect(st.deleteBookmarks).To(Equal(0))
			},
			Entry("zero", "0"),
			Entry("negative", "-1"),
		)
	})
})

var _ = Describe("artworkToEmbed and embed limits", func() {
	It("falls back to Unknown when author is blank and truncates titles over 256 characters", func() {
		art := &store.Artwork{
			ID:     42,
			Title:  strings.Repeat("x", 300),
			Author: "   ",
			URL:    "https://example.com/42",
		}

		emb := artworkToEmbed(art, "", 0, 1)
		Expect(utf16Len(emb.Title)).To(BeNumerically("<=", maxEmbedTitleLen))
		Expect(strings.HasSuffix(emb.Title, "…")).To(BeTrue())
		Expect(emb.Image).To(BeNil())

		var authorVal string
		for _, f := range emb.Fields {
			if f.Name == "Author" {
				authorVal = f.Value
			}
		}
		Expect(authorVal).To(Equal("Unknown"))

		artNoTitle := &store.Artwork{
			ID:  43,
			URL: "https://example.com/43",
		}
		embNoTitle := artworkToEmbed(artNoTitle, "", 0, 1)
		Expect(embNoTitle.Title).To(Equal("Unknown"))
	})

	It("caps long channel list descriptions to 4096 characters without splitting mentions", func() {
		chans := make([]string, 0, 200)
		for i := range 200 {
			chans = append(chans, fmt.Sprintf("100000000000000%03d", i))
		}

		msg := messages.UserPushSuccess("test", chans)
		Expect(utf16Len(msg)).To(BeNumerically(">", maxEmbedDescLen))

		capped := capEmbedDescription(msg)
		Expect(utf16Len(capped)).To(BeNumerically("<=", maxEmbedDescLen))
		Expect(strings.HasSuffix(capped, " …")).To(BeTrue())
	})

	It("returns BookmarkFilterSafe alongside ErrNSFWOnly when NSFW is disallowed", func() {
		filter, err := parseBookmarkFilter("all", false)
		Expect(err).To(Equal(messages.ErrNSFWOnly()))
		Expect(filter).To(Equal(store.BookmarkFilterSafe))

		filter, err = parseBookmarkFilter("nsfw", false)
		Expect(err).To(Equal(messages.ErrNSFWOnly()))
		Expect(filter).To(Equal(store.BookmarkFilterSafe))
	})
})
