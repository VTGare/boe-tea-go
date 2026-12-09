package commands

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/VTGare/boe-tea-go/bot"
	"github.com/VTGare/boe-tea-go/messages"
	"github.com/VTGare/boe-tea-go/store"
	"github.com/VTGare/gumi/v2"
	"github.com/VTGare/gumi/v2/gumitest"
	disgobot "github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type userGroupStubStore struct {
	store.Store
	user            *store.User
	createdGroups   []*store.Group
	createdPairs    []*store.Group
	addedChannels   []string
	editedParents   []string
	deleteBookmarks int
}

func (s *userGroupStubStore) User(_ context.Context, _ string) (*store.User, error) {
	return s.user, nil
}

func (s *userGroupStubStore) CreateCrosspostGroup(_ context.Context, _ string, group *store.Group) (*store.User, error) {
	s.createdGroups = append(s.createdGroups, group)

	return s.user, nil
}

func (s *userGroupStubStore) CreateCrosspostPair(_ context.Context, _ string, group *store.Group) (*store.User, error) {
	s.createdPairs = append(s.createdPairs, group)

	return s.user, nil
}

func (s *userGroupStubStore) AddCrosspostChannel(_ context.Context, _, _, channel string) (*store.User, error) {
	s.addedChannels = append(s.addedChannels, channel)

	return s.user, nil
}

func (s *userGroupStubStore) EditCrosspostParent(_ context.Context, _, _, parent string) (*store.User, error) {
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
		client  *disgobot.Client
		st      *userGroupStubStore
		router  *gumi.Router
		lastErr error
		nextUID snowflake.ID
	)

	BeforeEach(func() {
		client, _ = gumitest.NewClient()
		lastErr = nil
		nextUID = userID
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
				case strings.HasSuffix(req.URL.Path, "/callback"):
					return sauceJSONResp(req, http.StatusNoContent, nil), nil
				case req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/guilds/"+guildID.String()+"/members/"):
					return sauceJSONResp(req, http.StatusOK, map[string]any{
						"user":      map[string]any{"id": userID.String(), "username": "user"},
						"roles":     []string{},
						"joined_at": gumitest.Timestamp,
					}), nil
				case req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/channels/"+missingChID.String()):
					return sauceJSONResp(req, http.StatusNotFound, map[string]any{"code": 10003, "message": "Unknown Channel"}), nil
				default:
					return sauceJSONResp(req, http.StatusOK, make(map[string]any)), nil
				}
			},
		}

		router = gumi.New(gumi.Config{
			ErrorHandler: func(_ *gumi.Context, err error) {
				lastErr = err
			},
		})

		b := &bot.Bot{Router: router, Store: st}
		router.MustRegister(userGroup(b)...)
	})

	runSub := func(cmd, sub string, opts ...gumitest.Option) {
		nextUID++
		ev := gumitest.Command(nextUID, cmd, gumitest.Sub(sub, opts...)).
			InGuild(guildID, sfwChanA).Event(client)
		router.HandleInteraction(ev)
	}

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
