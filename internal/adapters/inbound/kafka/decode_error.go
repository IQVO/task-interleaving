package kafka

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"

	ce "github.com/cloudevents/sdk-go/v2/event"
)

// dataAs is e.DataAs with a value-free error: the SDK's error prints the whole
// payload, and json's and time's own errors quote values. Only the failing
// field and JSON kind are named.
func dataAs(e ce.Event, dst any) error {
	if err := e.DataAs(dst); err == nil {
		return nil
	}
	// Decode once more, into a scratch value, to learn what failed.
	err := json.Unmarshal(e.Data(), reflect.New(reflect.TypeOf(dst).Elem()).Interface())
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) {
		kind, _, _ := strings.Cut(typeErr.Value, " ") // "number 1.5" -> "number"
		return fmt.Errorf("data field %q has the wrong JSON type (%s)", typeErr.Field, kind)
	}
	var syntaxErr *json.SyntaxError
	if errors.As(err, &syntaxErr) {
		return errors.New("data is not valid JSON")
	}
	return errors.New("data cannot be decoded")
}
