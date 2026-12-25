package kafka

import (
	"errors"
	"strings"
	"testing"

	ce "github.com/cloudevents/sdk-go/v2/event"
)

func TestDecodeErrorsQuoteNoPayload(t *testing.T) {
	const secret = "secret-value"
	for name, data := range map[string]string{
		"wrong type": `{"task_id":7,"station_id":"` + secret + `"}`,
		"bad time":   `{"claimed_at":"` + secret + `"}`,
		"not JSON":   `{"task_id":` + secret,
	} {
		e := ce.New()
		e.SetDataContentType(ce.ApplicationJSON)
		e.DataEncoded = []byte(data)
		_, err := decodeData[taskClaimedData](e)
		if !errors.Is(err, errBadPayload) {
			t.Fatalf("%s: err = %v, want errBadPayload", name, err)
		}
		if strings.Contains(err.Error(), secret) {
			t.Errorf("%s: the error quotes the payload: %v", name, err)
		}
	}
}
