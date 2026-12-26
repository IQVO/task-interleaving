package errdesc_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/claudioed/task-interleaving/internal/application/errdesc"
)

func TestDescribeDropsQuotedValues(t *testing.T) {
	_, timeErr := time.Parse(time.RFC3339, "secret-time")
	_, numErr := strconv.Atoi("secret-num")
	var n struct{ A int }
	typeErr := json.Unmarshal([]byte(`{"A":1234.5}`), &n)
	urlErr := &url.Error{Op: "Get", URL: "http://u:secret-pw@h/p?q=secret-q", Err: errors.New("refused")}
	for _, err := range []error{timeErr, numErr, typeErr, urlErr} {
		got := errdesc.Describe(fmt.Errorf("context: %w", err))
		if strings.Contains(got, "secret") || strings.Contains(got, "1234") || !strings.HasPrefix(got, "context: ") {
			t.Errorf("Describe = %q", got)
		}
	}
}
