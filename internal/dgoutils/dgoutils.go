package dgoutils

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
)

const MaxRangeSpan = 1000

var (
	ErrNotRange      = errors.New("not range")
	ErrRangeSyntax   = errors.New("range low is higher than range high")
	ErrRangeTooLarge = errors.New("range is too large")
)

// TrimmerRaw trims <> in case someone wraps the link in it, and characters '!', '@', '#', and '&' for channels and user mentions.
func TrimmerRaw(arg string) string {
	return strings.Trim(arg, "<!@#&>")
}

type Range struct {
	Low  int
	High int
}

func NewRange(s string) (*Range, error) {
	before, after, ok := strings.Cut(s, "-")
	if !ok {
		return nil, ErrNotRange
	}

	low, err := strconv.Atoi(before)
	if err != nil {
		return nil, err
	}

	high, err := strconv.Atoi(after)
	if err != nil {
		return nil, err
	}

	if low > high {
		return nil, ErrRangeSyntax
	}

	// Unsigned subtraction avoids signed overflow when low and high sit near int limits.
	if uint64(high)-uint64(low) >= MaxRangeSpan {
		return nil, ErrRangeTooLarge
	}

	return &Range{
		Low:  low,
		High: high,
	}, nil
}

func (r *Range) Array() []int {
	n := r.count()
	arr := make([]int, 0, n)
	for i := range n {
		arr = append(arr, r.Low+i)
	}

	return arr
}

func (r *Range) count() int {
	if r == nil || r.Low > r.High {
		return 0
	}

	diff := uint64(r.High) - uint64(r.Low)
	if diff >= MaxRangeSpan {
		return MaxRangeSpan
	}

	return int(diff) + 1
}

// IDString formats a Discord ID the way the store keeps it, with "" for
// none.
func IDString(id snowflake.ID) string {
	if id == 0 {
		return ""
	}

	return id.String()
}

// ParseID is 0 for IDs that don't parse.
func ParseID(s string) snowflake.ID {
	id, _ := snowflake.Parse(s)

	return id
}

// IsForbidden reports whether Discord refused a request with 403. DisGo's
// error text has the JSON error code, not the status.
func IsForbidden(err error) bool {
	var restErr *rest.Error

	return errors.As(err, &restErr) && restErr != nil && restErr.Response != nil && restErr.Response.StatusCode == http.StatusForbidden
}

// IsNotFound reports whether Discord returned 404.
func IsNotFound(err error) bool {
	var restErr *rest.Error

	return errors.As(err, &restErr) && restErr != nil && restErr.Response != nil && restErr.Response.StatusCode == http.StatusNotFound
}

// IsReactionBlocked reports whether Discord rejected a reaction with code 90001
// because the message author blocked the bot.
func IsReactionBlocked(err error) bool {
	var restErr *rest.Error

	return errors.As(err, &restErr) && restErr != nil && restErr.Code == rest.JSONErrorCodeReactionBlocked
}

func SendDM(c *bot.Client, userID snowflake.ID, embed discord.Embed) error {
	ch, err := c.Rest.CreateDMChannel(userID)
	if err != nil {
		return fmt.Errorf("failed to create private channel: %w", err)
	}

	if _, err := c.Rest.CreateMessage(ch.ID(), discord.MessageCreate{Embeds: []discord.Embed{embed}}); err != nil {
		return fmt.Errorf("failed to send a direct message: %w", err)
	}

	return nil
}
