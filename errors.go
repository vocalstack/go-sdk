package vocalstack

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type APIError struct {
	Code       string
	Message    string
	Retryable  bool
	StatusCode int
	Details    any
	Header     http.Header
	Body       []byte
	RequestID  string

	cause error
}

func (e *APIError) Error() string {
	var b strings.Builder
	b.WriteString("vocalstack: ")
	b.WriteString(e.Code)
	if e.StatusCode != 0 {
		fmt.Fprintf(&b, " (%d)", e.StatusCode)
	}
	if e.Message != "" && e.Message != e.Code {
		b.WriteString(": ")
		b.WriteString(e.Message)
	}
	return b.String()
}

func (e *APIError) Unwrap() error { return e.cause }

func (e *APIError) Is(target error) bool {
	t, ok := target.(*APIError)
	if !ok {
		return false
	}
	return t.Code != "" && t.Code == e.Code && (t.StatusCode == 0 || t.StatusCode == e.StatusCode)
}

func (e *APIError) RetryAfter() (time.Duration, bool) {
	if e.Header == nil {
		return 0, false
	}
	return parseRetryAfter(e.Header.Get("Retry-After"))
}

func parseRetryAfter(v string) (time.Duration, bool) {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0, false
	}
	if f, err := strconv.ParseFloat(v, 64); err == nil {
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		if f < 0 {
			f = 0
		}
		return time.Duration(f * float64(time.Second)), true
	}
	if at, err := http.ParseTime(v); err == nil {
		d := time.Until(at)
		if d < 0 {
			d = 0
		}
		return d, true
	}
	return 0, false
}

func ErrorCode(err error) string {
	var e *APIError
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

func IsRetryable(err error) bool {
	var e *APIError
	return errors.As(err, &e) && e.Retryable
}

func newError(code, message string, retryable bool) *APIError {
	return &APIError{Code: code, Message: message, Retryable: retryable}
}

func capacityExceeded(message string) *APIError {
	return newError("capacity_exceeded", message, true)
}

func fromEnvelope(body []byte, status int, header http.Header) *APIError {
	var env struct {
		Code      *string `json:"code"`
		Message   string  `json:"message"`
		RequestID string  `json:"requestId"`
		Data      *struct {
			Retryable bool `json:"retryable"`
			Details   any  `json:"details"`
		} `json:"data"`
	}
	e := &APIError{StatusCode: status, Header: header, Body: body}
	if header != nil {
		e.RequestID = header.Get("X-Request-Id")
	}
	if json.Unmarshal(body, &env) == nil && env.Code != nil {
		e.Code = *env.Code
		e.Message = env.Message
		if e.Message == "" {
			e.Message = e.Code
		}
		if env.Data != nil {
			e.Retryable = env.Data.Retryable
			e.Details = env.Data.Details
		}
		if env.RequestID != "" {
			e.RequestID = env.RequestID
		}
		return e
	}
	e.Code = "internal"
	e.Message = fmt.Sprintf("unexpected error (status %d)", status)
	return e
}

func fromOAuth(body []byte, status int, header http.Header) *APIError {
	var o struct {
		Error       *string `json:"error"`
		Description string  `json:"error_description"`
	}
	if status == 400 && json.Unmarshal(body, &o) == nil && o.Error != nil {
		msg := o.Description
		if msg == "" {
			msg = *o.Error
		}
		return &APIError{Code: *o.Error, Message: msg, StatusCode: status, Header: header, Body: body}
	}
	return fromEnvelope(body, status, header)
}

func upgradeRefused(status int, body []byte, header http.Header) *APIError {
	var parsed struct {
		Code *string `json:"code"`
	}
	ours := len(body) > 0 && json.Unmarshal(body, &parsed) == nil && parsed.Code != nil
	if status == 503 {
		if ours && *parsed.Code == "unavailable" {
			return fromEnvelope(body, status, header)
		}
		e := capacityExceeded("stream host answered 503 (fleet saturated)")
		e.StatusCode, e.Header, e.Body = status, header, body
		return e
	}
	if (status == 502 || status == 504) && !ours {
		e := capacityExceeded(fmt.Sprintf("stream host answered %d (no engine answered in time)", status))
		e.StatusCode, e.Header, e.Body = status, header, body
		return e
	}
	return fromEnvelope(body, status, header)
}

func engineLost(closeCode int) *APIError {
	how := ""
	if closeCode > 0 {
		how = fmt.Sprintf(" (close %d)", closeCode)
	}
	return newError("engine_lost", "The connection to the transcription engine closed before the realtime session finished"+how+"; open a new realtime session to continue.", true)
}
