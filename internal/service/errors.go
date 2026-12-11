package service

import (
	"errors"
	"fmt"

	"github.leon123858.instagramCLI/internal/graph"
	"github.leon123858.instagramCLI/internal/store"
)

// Exit codes returned by the CLI binary for AI Agent automation.
const (
	ExitOK         = 0
	ExitGeneralErr = 1
	ExitAuthErr    = 2
	ExitTargetErr  = 3
	ExitRetryErr   = 4
)

// AppError provides a structured error code and message for JSON CLI envelopes.
type AppError struct {
	Code    graph.ErrorKind `json:"code"`
	Message string          `json:"message"`
	Cause   error           `json:"-"`
}

func (e *AppError) Error() string {
	return e.Message
}

func (e *AppError) Unwrap() error {
	return e.Cause
}

// ExitCode maps AppError.Code to a deterministic CLI process exit code.
func (e *AppError) ExitCode() int {
	if e == nil {
		return ExitOK
	}
	switch e.Code {
	case graph.ErrKindAuth, graph.ErrKindPermission:
		return ExitAuthErr
	case graph.ErrKindNotFound, graph.ErrKindValidation, graph.ErrKindWindow:
		return ExitTargetErr
	case graph.ErrKindRateLimit, graph.ErrKindNetwork:
		return ExitRetryErr
	default:
		return ExitGeneralErr
	}
}

// WrapError converts store, graph, or generic errors into an *AppError.
func WrapError(err error) *AppError {
	if err == nil {
		return nil
	}
	var appErr *AppError
	if errors.As(err, &appErr) {
		return appErr
	}
	var gErr *graph.GraphError
	if errors.As(err, &gErr) {
		return &AppError{
			Code:    gErr.Kind,
			Message: gErr.Error(),
			Cause:   gErr,
		}
	}
	if errors.Is(err, store.ErrNoAccountLoggedIn) || errors.Is(err, store.ErrAccountNotFound) {
		return &AppError{
			Code:    graph.ErrKindAuth,
			Message: err.Error(),
			Cause:   err,
		}
	}
	if errors.Is(err, store.ErrTargetNotFound) {
		return &AppError{
			Code:    graph.ErrKindNotFound,
			Message: err.Error(),
			Cause:   err,
		}
	}
	return &AppError{
		Code:    graph.ErrKindAPI,
		Message: err.Error(),
		Cause:   err,
	}
}

func newValidationError(format string, args ...any) *AppError {
	return &AppError{
		Code:    graph.ErrKindValidation,
		Message: fmt.Sprintf(format, args...),
	}
}
