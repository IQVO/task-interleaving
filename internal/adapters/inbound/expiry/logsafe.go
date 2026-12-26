package expiry

import "github.com/claudioed/task-interleaving/internal/application/errdesc"

// Use-case errors can quote external input and database content: log them
// through errdesc, which drops PostgreSQL text and line breaks (ADR 0016).
func sanitizeErr(err error) string { return errdesc.Describe(err) }
