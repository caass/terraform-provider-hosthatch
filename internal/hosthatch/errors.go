// SPDX-License-Identifier: MPL-2.0

package hosthatch

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// Error codes the provider acts on. The API has more, and may add others.
const (
	CodeConflict  = "conflict"
	CodeKeyExists = "key_exists"
	CodeNotFound  = "not_found"
)

// Error is an error answer from the API, an RFC 9457 problem document.
type Error struct {
	Status int          `json:"status"`
	Code   string       `json:"code"`
	Title  string       `json:"title"`
	Detail string       `json:"detail"`
	Fields []FieldError `json:"errors"`

	// KeyID is the existing key's id on CodeKeyExists.
	KeyID int64 `json:"key_id"`
}

// FieldError is one problem with a request, on a validation error.
type FieldError struct {
	// Field is empty for a problem with the request as a whole.
	Field   string `json:"field"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

func newError(status int, body []byte) *Error {
	e := &Error{}
	if err := json.Unmarshal(body, e); err != nil {
		// Not from the API itself, such as a proxy's HTML error page.
		e = &Error{}
	}
	e.Status = status
	return e
}

func (e *Error) Error() string {
	var b strings.Builder
	switch {
	case e.Detail != "":
		b.WriteString(e.Detail)
	case e.Title != "":
		b.WriteString(e.Title)
	default:
		b.WriteString("unexpected answer from the HostHatch API")
	}
	if e.Code != "" {
		fmt.Fprintf(&b, " (%d %s)", e.Status, e.Code)
	} else {
		fmt.Fprintf(&b, " (%d %s)", e.Status, http.StatusText(e.Status))
	}
	for _, f := range e.Fields {
		b.WriteString("\n- ")
		if f.Field != "" {
			b.WriteString(f.Field + ": ")
		}
		b.WriteString(f.Message)
	}
	return b.String()
}

// IsCode reports whether err is an API error with the given code.
func IsCode(err error, code string) bool {
	var e *Error
	return errors.As(err, &e) && e.Code == code
}
