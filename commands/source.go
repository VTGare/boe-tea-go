package commands

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/VTGare/boe-tea-go/bot"
	"github.com/VTGare/boe-tea-go/internal/dgoutils"
	"github.com/VTGare/boe-tea-go/internal/embeds"
	"github.com/VTGare/boe-tea-go/messages"
	"github.com/VTGare/gumi/v2"
	"github.com/VTGare/sengoku"
	disgobot "github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
)

var (
	imageRegex      = regexp.MustCompile(`(?i)(https?://(?:[a-z0-9\-]+\.)+[a-z]{2,6}(?:/[^/#?\s<>"'\[\]]+)+\.(?:jpe?g|gif|png|webp)(?:\?[^\s<>#"'()\[\]]*)?)(?:$|\s|[<>#"'()\[\]])`)
	messageRefRegex = regexp.MustCompile(`(?i)https?://(?:(?:www|ptb|canary)\.)?discord(?:app)?\.com/channels/(\d+)/(\d+)/(\d+)`)
	pximgRegex      = regexp.MustCompile(`(?i)https?://i\.pximg\.net/.+?/(\d+)(?:_p\d+)?(?:\.[a-z]+)?(?:$|[?#])`)
)

const (
	sauceRequiredPerms  = discord.PermissionViewChannel | discord.PermissionReadMessageHistory
	sauceMaxTitleRunes  = 256
	sauceMaxExtLinksLen = 1024
)

func sourceGroup(b *bot.Bot) []*gumi.Command {
	return []*gumi.Command{
		{
			Name:        "sauce",
			Category:    "Source",
			Aliases:     []string{"saucenao"},
			Description: "Search sauce on SauceNAO",
			Cooldown:    gumi.NewCooldown(gumi.CooldownUser, 1, 5*time.Second),
			Options: []*gumi.Option{
				gumi.String("url", "Image URL or Discord message link").Greedy().WithLength(1, 2000),
				gumi.Attachment("image", "Image to look up"),
				gumi.Boolean("private", "Only you can see the results").SlashOnly(),
			},
			Examples: []string{"sauce https://imagehosting.com/animegirl.png"},
			Handler:  sauce(b),
		},
		{
			Name:          "Find Sauce",
			Category:      "Source",
			Type:          gumi.MessageContext,
			Description:   "Find the source of images in a message",
			Cooldown:      gumi.NewCooldown(gumi.CooldownUser, 1, 5*time.Second),
			DisablePrefix: true,
			Handler:       sauce(b),
		},
		{
			Name:          "Find Sauce (Private)",
			Category:      "Source",
			Type:          gumi.MessageContext,
			Description:   "Find the source of images in a message, only you see the results",
			Cooldown:      gumi.NewCooldown(gumi.CooldownUser, 1, 5*time.Second),
			Ephemeral:     true,
			DisablePrefix: true,
			Handler:       sauce(b),
		},
	}
}

func sauce(b *bot.Bot) gumi.Handler {
	return func(ctx *gumi.Context) error {
		if ctx.Options.Bool("private") {
			ctx.SetEphemeral(true)
		}

		if err := ctx.Defer(); err != nil {
			return err
		}

		imgURL, err := resolveSauceImage(ctx)
		if err != nil {
			return err
		}

		if imgURL == "" {
			return messages.SauceNoImage()
		}

		return searchSauce(ctx, b, imgURL)
	}
}

func resolveSauceImage(ctx *gumi.Context) (string, error) {
	if ctx.TargetMessage != nil {
		if ctx.TargetMessage.ChannelID != ctx.ChannelID() ||
			(ctx.TargetMessage.GuildID != nil && *ctx.TargetMessage.GuildID != ctx.GuildID()) {
			targetGuildID := ctx.GuildID()
			if ctx.TargetMessage.GuildID != nil {
				targetGuildID = *ctx.TargetMessage.GuildID
			}

			if err := authorizeMessageAccess(ctx, targetGuildID, ctx.TargetMessage.ChannelID); err != nil {
				return "", err
			}
		}

		imgURL := findDirectMessageImage(ctx.TargetMessage)
		if imgURL == "" {
			imgURL = findReferencedMessageImage(ctx, ctx.TargetMessage)
		}

		return imgURL, nil
	}

	var imageURL string
	att := ctx.Options.Attachment("image")
	if att != nil && isImageAttachment(*att) {
		imageURL = att.URL
	}

	query := ctx.Options.String("url")

	switch {
	case imageURL != "":
		return imageURL, nil
	case ctx.IsMessage():
		return findImage(ctx, ctx.Message, strings.Fields(query))
	case query != "":
		if match := extractImageURL(query); match != "" {
			return match, nil
		}

		ref, err := findImageMessageReference(ctx, query)
		if err != nil {
			var userErr *messages.UserErr
			if errors.As(err, &userErr) {
				return "", err
			}

			return "", nil
		}

		return ref, nil
	case att == nil:
		return findRecentChannelImage(ctx, ctx.ChannelID(), 0), nil
	}

	return "", nil
}

func searchSauce(ctx *gumi.Context, b *bot.Bot, url string) error {
	sauces, err := b.Sengoku.Search(url)
	if err != nil {
		switch {
		case errors.Is(err, sengoku.ErrRateLimitReached):
			return messages.SauceRateLimit()
		default:
			return messages.SauceError(err)
		}
	}

	filtered := make([]*sengoku.Sauce, 0)
	for _, sauce := range sauces {
		if sauce.Similarity > 70.0 && sauce.Pretty {
			filtered = append(filtered, sauce)
		}
	}

	if len(filtered) == 0 {
		return messages.SauceNotFound(url)
	}

	return replyPages(ctx, b, sauceNAOEmbeds(filtered))
}

func sauceNAOEmbeds(sauces []*sengoku.Sauce) []discord.Embed {
	sauceEmbeds := make([]discord.Embed, 0, len(sauces))

	toEmbed := func(source *sengoku.Sauce, index, l int) discord.Embed {
		eb := embeds.NewBuilder()

		titleBuilder := strings.Builder{}
		if l > 1 {
			fmt.Fprintf(&titleBuilder, "[%v/%v] ", index+1, l)
		}

		title := strings.TrimSpace(source.Title)
		if title == "" {
			title = "No title"
		}

		titleBuilder.WriteString(title)

		eb.Title(truncateUTF16(titleBuilder.String(), sauceMaxTitleRunes))
		if source.Author != nil {
			name := strings.TrimSpace(source.Author.Name)
			authorURL := strings.TrimSpace(source.Author.URL)
			if name != "" || authorURL != "" {
				if name == "" {
					name = "Unknown"
				}

				eb.AddField("Artist", truncateUTF16(messages.NamedLink(name, authorURL), maxEmbedFieldValueLen))
			}
		}

		if source.URLs != nil {
			handleURLs(source, eb)
		}

		eb.AddField("Similarity", strconv.FormatFloat(source.Similarity, 'f', 2, 64))
		eb.Thumbnail(source.Thumbnail)

		return eb.Finalize()
	}

	for index, sauce := range sauces {
		embed := toEmbed(sauce, index, len(sauces))
		sauceEmbeds = append(sauceEmbeds, embed)
	}

	return sauceEmbeds
}

func handleURLs(source *sengoku.Sauce, eb *embeds.Builder) {
	sourceURL := source.URLs.Source
	if pixivURL, ok := pixivArtworkURL(sourceURL); ok {
		sourceURL = pixivURL
	}

	if uri, err := url.ParseRequestURI(sourceURL); err == nil {
		eb.URL(uri.String())
		eb.AddField("URL", truncateUTF16(uri.String(), maxEmbedFieldValueLen))
	}

	if len(source.URLs.ExternalURLs) == 0 {
		return
	}

	const sep = " • "
	var sb strings.Builder
	for index, uri := range source.URLs.ExternalURLs {
		if uri == "" {
			continue
		}

		link := messages.NamedLink(externalLinkLabel(uri, index), uri)
		added := len(link)
		if sb.Len() > 0 {
			added += len(sep)
		}

		if sb.Len()+added > sauceMaxExtLinksLen {
			break
		}

		if sb.Len() > 0 {
			sb.WriteString(sep)
		}

		sb.WriteString(link)
	}

	if sb.Len() > 0 {
		eb.AddField("External links", sb.String())
	}
}

func externalLinkLabel(uri string, index int) string {
	switch {
	case strings.Contains(uri, "twitter"):
		return "Twitter"
	case strings.Contains(uri, "danbooru"):
		return "Danbooru"
	case strings.Contains(uri, "gelbooru"):
		return "Gelbooru"
	default:
		return "URL " + strconv.Itoa(index+1)
	}
}

func pixivArtworkURL(raw string) (string, bool) {
	matches := pximgRegex.FindStringSubmatch(raw)
	if len(matches) < 2 {
		return raw, false
	}

	return fmt.Sprintf("https://pixiv.net/artworks/%s", matches[1]), true
}

func extractImageURL(s string) string {
	matches := imageRegex.FindStringSubmatch(s)
	if len(matches) < 2 {
		return ""
	}

	return matches[1]
}

func isHTTPURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return false
	}

	return u.Scheme == "http" || u.Scheme == "https"
}

func embedResourceURL(res *discord.EmbedResource) string {
	if res == nil {
		return ""
	}

	if isHTTPURL(res.URL) {
		return res.URL
	}

	if isHTTPURL(res.ProxyURL) {
		return res.ProxyURL
	}

	return ""
}

func canReadChannelHistory(ctx *gumi.Context) bool {
	if ctx.GuildID() == 0 {
		return true
	}

	perms, err := ctx.Permissions()
	return err == nil && perms.Has(sauceRequiredPerms)
}

func findRecentChannelImage(ctx *gumi.Context, channelID, before snowflake.ID) string {
	if !canReadChannelHistory(ctx) {
		return ""
	}

	if ctx.Client == nil || ctx.Client.Rest == nil {
		return ""
	}

	msgs, err := ctx.Client.Rest.GetMessages(channelID, 0, before, 0, 5)
	if err != nil {
		return ""
	}

	return findImageMessages(msgs)
}

func findImage(ctx *gumi.Context, m *discord.Message, args []string) (string, error) {
	if len(args) > 0 {
		if match := extractImageURL(args[0]); match != "" {
			return match, nil
		}

		ref, err := findImageMessageReference(ctx, args[0])
		if err != nil {
			var userErr *messages.UserErr
			if errors.As(err, &userErr) {
				return "", err
			}
		} else if ref != "" {
			return ref, nil
		}
	}

	if url := findDirectMessageImage(m); url != "" {
		return url, nil
	}

	if url := findReferencedMessageImage(ctx, m); url != "" {
		return url, nil
	}

	return findRecentChannelImage(ctx, m.ChannelID, m.ID), nil
}

func isImageAttachment(att discord.Attachment) bool {
	if att.URL == "" {
		return false
	}

	if att.ContentType != nil && strings.HasPrefix(strings.ToLower(*att.ContentType), "image/") {
		return true
	}

	return extractImageURL(att.URL) != ""
}

func findDirectMessageImage(m *discord.Message) string {
	if m == nil {
		return ""
	}

	if match := extractImageURL(m.Content); match != "" {
		return match
	}

	for _, att := range m.Attachments {
		if isImageAttachment(att) {
			return att.URL
		}
	}

	for _, emb := range m.Embeds {
		if imgURL := embedResourceURL(emb.Image); imgURL != "" {
			return imgURL
		}
	}

	for _, emb := range m.Embeds {
		if thumbURL := embedResourceURL(emb.Thumbnail); thumbURL != "" {
			return thumbURL
		}
	}

	return ""
}

func findReferencedMessageImage(ctx *gumi.Context, m *discord.Message) string {
	ref := m.MessageReference
	if ref == nil || ref.ChannelID == nil || ref.MessageID == nil {
		return ""
	}

	allowed := *ref.ChannelID == m.ChannelID && (ref.GuildID == nil || *ref.GuildID == ctx.GuildID())
	if !allowed && ref.GuildID != nil {
		allowed = authorizeMessageAccess(ctx, *ref.GuildID, *ref.ChannelID) == nil
	}

	if !allowed {
		return ""
	}

	url, err := findImageInMessage(ctx.Client, *ref.ChannelID, *ref.MessageID)
	if err != nil {
		return ""
	}

	return url
}

func findImageMessages(messages []discord.Message) string {
	for i := range messages {
		if imgURL := findDirectMessageImage(&messages[i]); imgURL != "" {
			return imgURL
		}
	}

	return ""
}

func findImageMessageReference(ctx *gumi.Context, arg string) (string, error) {
	matches := messageRefRegex.FindStringSubmatch(arg)
	if matches == nil {
		return "", nil
	}

	linkGuildID := dgoutils.ParseID(matches[1])
	linkChannelID := dgoutils.ParseID(matches[2])
	linkMessageID := dgoutils.ParseID(matches[3])
	if linkGuildID == 0 || linkChannelID == 0 || linkMessageID == 0 {
		return "", messages.SauceAccessDenied()
	}

	if err := authorizeMessageAccess(ctx, linkGuildID, linkChannelID); err != nil {
		return "", err
	}

	return findImageInMessage(ctx.Client, linkChannelID, linkMessageID)
}

func authorizeMessageAccess(ctx *gumi.Context, linkGuildID, linkChannelID snowflake.ID) error {
	if ctx == nil || ctx.Client == nil || ctx.Client.Caches == nil {
		return messages.SauceAccessDenied()
	}

	if ctx.GuildID() == 0 || ctx.GuildID() != linkGuildID {
		return messages.SauceAccessDenied()
	}

	ch, err := fetchChannel(ctx.Client, linkChannelID)
	if err != nil {
		return messages.SauceAccessDenied()
	}

	targetCh, ok := ch.(discord.GuildChannel)
	if !ok || targetCh.GuildID() != linkGuildID {
		return messages.SauceAccessDenied()
	}

	permCh, privateThread, err := resolvePermChannel(ctx.Client, targetCh)
	if err != nil {
		return messages.SauceAccessDenied()
	}

	member, err := resolveMember(ctx, linkGuildID)
	if err != nil {
		return messages.SauceAccessDenied()
	}

	perms := ctx.Client.Caches.MemberPermissionsInChannel(permCh, member)
	if !perms.Has(sauceRequiredPerms) {
		return messages.SauceAccessDenied()
	}

	if privateThread != nil && !perms.Has(discord.PermissionManageThreads) {
		if !isThreadMember(ctx.Client, privateThread.ID(), member.User.ID) {
			return messages.SauceAccessDenied()
		}
	}

	return nil
}

func resolvePermChannel(c *disgobot.Client, targetCh discord.GuildChannel) (discord.GuildChannel, *discord.GuildThread, error) {
	th, isThread := asGuildThread(targetCh)
	if !isThread {
		return targetCh, nil, nil
	}

	if th == nil {
		return nil, nil, errors.New("nil thread channel")
	}

	parentID := th.ParentID()
	if parentID == nil {
		return nil, nil, errors.New("thread missing parent")
	}

	parent, err := fetchChannel(c, *parentID)
	if err != nil {
		return nil, nil, err
	}

	parentGuildCh, ok := parent.(discord.GuildChannel)
	if !ok || parentGuildCh.GuildID() != targetCh.GuildID() {
		return nil, nil, errors.New("invalid thread parent")
	}

	var privateThread *discord.GuildThread
	if th.Type() == discord.ChannelTypeGuildPrivateThread {
		privateThread = th
	}

	return parentGuildCh, privateThread, nil
}

func resolveMember(ctx *gumi.Context, guildID snowflake.ID) (discord.Member, error) {
	if m := ctx.Member(); m != nil {
		member := *m
		if member.GuildID == 0 {
			member.GuildID = guildID
		}

		if member.User.ID == 0 {
			member.User.ID = ctx.AuthorID()
		}

		return member, nil
	}

	authorID := ctx.AuthorID()
	if authorID == 0 || ctx.Client.Rest == nil {
		return discord.Member{}, errors.New("missing author or rest client")
	}

	m, err := ctx.Client.Rest.GetMember(guildID, authorID)
	if err != nil || m == nil {
		return discord.Member{}, errors.New("member lookup failed")
	}

	member := *m
	if member.GuildID == 0 {
		member.GuildID = guildID
	}

	if member.User.ID == 0 {
		member.User.ID = authorID
	}

	return member, nil
}

func isThreadMember(c *disgobot.Client, threadID, userID snowflake.ID) bool {
	if c.Caches != nil {
		if _, ok := c.Caches.ThreadMember(threadID, userID); ok {
			return true
		}
	}

	if c.Rest == nil {
		return false
	}

	_, err := c.Rest.GetThreadMember(threadID, userID, false)

	return err == nil
}

func findImageInMessage(c *disgobot.Client, channelID, messageID snowflake.ID) (string, error) {
	m, err := c.Rest.GetMessage(channelID, messageID)
	if err != nil {
		return "", err
	}

	return findImageMessages([]discord.Message{*m}), nil
}
