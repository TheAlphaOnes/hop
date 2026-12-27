// Package notify tells the owner of a machine that something is over, or waits.
package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// longest is how long a notice may take. Nothing depends on it.
const longest = 10 * time.Second

func Check(address string) error {
	u, err := url.Parse(address)
	if err != nil || u.Host == "" || u.Scheme != "https" && u.Scheme != "http" {
		return errors.New("use an address such as https://ntfy.sh/my-secret-topic, or a webhook of Slack or Discord")
	}
	return nil
}

// Send posts a text. Slack and Discord want it in JSON, each in its own way. All
// others get it as it is, which is what ntfy wants.
func Send(address, text string) error {
	u, err := url.Parse(address)
	if err != nil {
		return errors.New("bad address")
	}
	kind, body := "text/plain; charset=utf-8", []byte(text)
	field := ""
	switch host := u.Hostname(); {
	case host == "hooks.slack.com":
		field = "text"
	case host == "discord.com" || strings.HasSuffix(host, ".discord.com") || host == "discordapp.com":
		field = "content"
	}
	if field != "" {
		if body, err = json.Marshal(map[string]string{field: text}); err != nil {
			return err
		}
		kind = "application/json"
	}
	ctx, cancel := context.WithTimeout(context.Background(), longest)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, address, bytes.NewReader(body))
	if err != nil {
		return errors.New("bad address")
	}
	req.Header.Set("Content-Type", kind)
	answer, err := http.DefaultClient.Do(req)
	if err != nil {
		var u *url.Error // without the address, which is often a secret
		if errors.As(err, &u) {
			err = u.Err
		}
		return err
	}
	answer.Body.Close()
	if answer.StatusCode >= 300 {
		return fmt.Errorf("it answered %s", answer.Status)
	}
	return nil
}
