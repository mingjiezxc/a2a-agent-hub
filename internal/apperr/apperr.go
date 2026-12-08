// Package apperr defines the API error model shared by all handlers.
package apperr

import (
	"errors"
	"fmt"
	"net/http"
)

// Code is the stable numeric error code returned in the JSON envelope.
type Code int

const (
	CodeInvalidRequest Code = 1001
	CodeUnauthorized   Code = 1002
	CodeForbidden      Code = 1003
	CodeNotFound       Code = 1004
	CodeConflict       Code = 1005
	CodeUpstream       Code = 1006
	CodeRateLimited    Code = 1007
	CodeInternal       Code = 1008
)

// Error is an application error with an HTTP status and user-facing message.
type Error struct {
	Code    Code
	Status  int
	Message string
	Err     error
}

func (e *Error) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("%s: %v", e.Message, e.Err)
	}
	return e.Message
}

func (e *Error) Unwrap() error { return e.Err }

func New(code Code, status int, message string) *Error {
	return &Error{Code: code, Status: status, Message: message}
}

func Wrap(code Code, status int, message string, err error) *Error {
	return &Error{Code: code, Status: status, Message: message, Err: err}
}

func Invalid(message string) *Error { return New(CodeInvalidRequest, http.StatusBadRequest, message) }
func Unauthorized(message string) *Error {
	return New(CodeUnauthorized, http.StatusUnauthorized, message)
}
func Forbidden(message string) *Error { return New(CodeForbidden, http.StatusForbidden, message) }
func NotFound(message string) *Error  { return New(CodeNotFound, http.StatusNotFound, message) }
func Conflict(message string) *Error  { return New(CodeConflict, http.StatusConflict, message) }
func RateLimited(message string) *Error {
	return New(CodeRateLimited, http.StatusTooManyRequests, message)
}
func Internal(err error) *Error {
	return Wrap(CodeInternal, http.StatusInternalServerError, "服务内部错误", err)
}
func Upstream(err error) *Error {
	return Wrap(CodeUpstream, http.StatusBadGateway, "上游服务调用失败", err)
}

// From maps any error to an *Error, preserving explicit app errors.
func From(err error) *Error {
	if err == nil {
		return nil
	}
	var ae *Error
	if errors.As(err, &ae) {
		return ae
	}
	return Internal(err)
}
