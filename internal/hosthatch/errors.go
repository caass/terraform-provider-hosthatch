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
	CodeAlreadyEnabled = "already_enabled"
	CodeConflict       = "conflict"
	CodeGroupInUse     = "group_in_use"
	CodeKeyExists      = "key_exists"
	CodeNameTaken      = "name_taken"
	CodeNotFound       = "not_found"
	CodeRuleExists     = "rule_exists"
	CodeUpstream       = "upstream_error"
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
	// GroupID is the group that has the name on CodeNameTaken.
	GroupID int64 `json:"group_id"`
	// OrderID and ActionID are the order or action a failed request may have
	// placed or started.
	OrderID  int64 `json:"order_id"`
	ActionID int64 `json:"action_id"`
	// Servers are the ones a group is attached to on CodeGroupInUse.
	Servers []string `json:"servers"`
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
