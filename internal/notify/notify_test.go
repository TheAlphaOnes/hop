package notify

import (
	"strings"
	"testing"
)

func TestCheck(t *testing.T) {
	for _, good := range []string{"https://ntfy.sh/x", "http://192.168.1.5:8080/up"} {
		if err := Check(good); err != nil {
			t.Error(good, err)
		}
	}
	for _, bad := range []string{"", "ntfy.sh/x", "file:///etc/passwd", "https://"} {
		if Check(bad) == nil {
			t.Error(bad)
		}
	}
}

func TestSendKeepsTheAddressSecret(t *testing.T) {
	err := Send("http://127.0.0.1:1/SECRET", "x")
	if err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Fatal(err)
	}
}
