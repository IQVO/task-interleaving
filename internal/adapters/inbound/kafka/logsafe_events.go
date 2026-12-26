package kafka

import (
	"errors"

	"github.com/claudioed/task-interleaving/internal/adapters/kafka/cloudevents"
	"github.com/claudioed/task-interleaving/internal/application/errdesc"
)

// Event-derived values (CloudEvent ids, types, subjects, payload fields, decode
// and use-case errors) are external input: strip CR and LF before they reach a
// log attribute so a crafted event cannot forge a log line, and never repeat
// the values an error quotes (ADR 0016).

// sanitizeErr is the loggable text of an error ("" for a nil error). The
// decoder errors of an invalid envelope quote its content, so only their class
// is reported.
func sanitizeErr(err error) string {
	if errors.Is(err, cloudevents.ErrNotCloudEvent) {
		return cloudevents.ErrNotCloudEvent.Error()
	}
	return errdesc.Describe(err)
}
