package ent

import "errors"

// NotFoundError is returned when a requested entity does not exist.
type NotFoundError struct {
	label string
}

// NewNotFoundError creates a NotFoundError for the given entity label.
func NewNotFoundError(label string) *NotFoundError {
	return &NotFoundError{label: label}
}

// Error implements the error interface.
func (e *NotFoundError) Error() string {
	return "ent: " + e.label + " not found"
}

// IsNotFound reports whether err is or wraps a *NotFoundError.
func IsNotFound(err error) bool {
	if err == nil {
		return false
	}
	var e *NotFoundError
	return errors.As(err, &e)
}

// MaskNotFound returns nil if err is a NotFoundError, otherwise returns err.
func MaskNotFound(err error) error {
	if IsNotFound(err) {
		return nil
	}
	return err
}

// NotSingularError is returned when a query expecting one row matched multiple rows.
type NotSingularError struct {
	label string
}

// NewNotSingularError creates a NotSingularError for the given entity label.
func NewNotSingularError(label string) *NotSingularError {
	return &NotSingularError{label: label}
}

// Error implements the error interface.
func (e *NotSingularError) Error() string {
	return "ent: " + e.label + " not singular"
}

// IsNotSingular reports whether err is or wraps a *NotSingularError.
func IsNotSingular(err error) bool {
	if err == nil {
		return false
	}
	var e *NotSingularError
	return errors.As(err, &e)
}

// ConstraintError is returned when a database constraint check fails.
type ConstraintError struct {
	msg  string
	wrap error
}

// NewConstraintError creates a ConstraintError with message and optional wrapped cause.
func NewConstraintError(msg string, wrap error) *ConstraintError {
	return &ConstraintError{msg: msg, wrap: wrap}
}

// Error implements the error interface.
func (e ConstraintError) Error() string {
	return "ent: constraint failed: " + e.msg
}

// Unwrap implements error unwrapping.
func (e *ConstraintError) Unwrap() error {
	return e.wrap
}

// IsConstraintError reports whether err is or wraps a *ConstraintError.
func IsConstraintError(err error) bool {
	if err == nil {
		return false
	}
	var e *ConstraintError
	return errors.As(err, &e)
}
