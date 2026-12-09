package twitter

import (
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/VTGare/boe-tea-go/artworks"
)

type twitterMatcher struct {
	regex *regexp.Regexp
}

func (tm twitterMatcher) Match(s string) (string, bool) {
	u, err := url.Parse(s)
	if err != nil {
		return "", false
	}

	if u.Scheme != "http" && u.Scheme != "https" {
		return "", false
	}

	if ok := tm.regex.MatchString(strings.ToLower(u.Hostname())); !ok {
		return "", false
	}

	parts := strings.FieldsFunc(u.Path, func(r rune) bool {
		return r == '/'
	})

	var snowflake string
	switch {
	case len(parts) >= 4 && strings.EqualFold(parts[0], "i") && strings.EqualFold(parts[1], "web") && isStatusSegment(parts[2]):
		snowflake = parts[3]
	case len(parts) >= 3 && isStatusSegment(parts[1]):
		snowflake = parts[2]
	default:
		return "", false
	}

	n, err := strconv.ParseUint(snowflake, 10, 64)
	if err != nil {
		return "", false
	}

	return strconv.FormatUint(n, 10), true
}

func isStatusSegment(seg string) bool {
	return strings.EqualFold(seg, "status") || strings.EqualFold(seg, "statuses")
}

func (twitterMatcher) Info() artworks.Info {
	return artworks.Info{Key: "twitter", Label: "Twitter"}
}
