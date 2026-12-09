package messages

import (
	"fmt"
	"net/url"
)

const maxSauceNotFoundDescLen = 4096

func SauceNotFound(uri string) error {
	const (
		header      = "Sorry, Boe Tea couldn't find the source, follow one of the links below to use other methods:\n"
		asciiPrefix = "https://ascii2d.net/search/url/"
	)

	google := NamedLink("• Google Image Search", "https://www.google.com/imghp")
	ascii2d := NamedLink("• ascii2d", asciiPrefix+url.QueryEscape(uri))

	desc := fmt.Sprintf("%s%s\n%s", header, ascii2d, google)
	if len(desc) > maxSauceNotFoundDescLen {
		ascii2d = NamedLink("• ascii2d", "https://ascii2d.net/")
		desc = fmt.Sprintf("%s%s\n%s", header, ascii2d, google)
	}

	return newUserError(desc)
}

func SauceNoImage() error {
	return newUserError(
		fmt.Sprintf(
			"Boe Tea couldn't find an image URL to search sauce for. Make sure there's an image:\n%v\n%v\n%v\n%v",
			"• In command argument, either direct image URL or Discord message URL",
			"• In last 5 messages in the channel, including embeds",
			"• In a message you're replying to",
			"• Attached to your message",
		),
	)
}

func SauceRateLimit() error {
	return newUserError("SauceNAO rate limited Boe Tea. Please try again later.")
}

func SauceError(err error) error {
	msg := fmt.Sprintf("SauceNAO returned an error. Please report it to the developer using `/feedback`.\n```\n%v\n```", err)
	return newUserError(msg, err)
}

func SauceAccessDenied() error {
	return newUserError("You can only look up messages from channels you have access to in this server.")
}
