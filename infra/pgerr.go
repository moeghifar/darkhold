package infra

import (
	"errors"

	"github.com/uptrace/bun/driver/pgdriver"
)

// SQLStateUniqueViolation is Postgres' 23505. Callers map it to HTTP 409.
const SQLStateUniqueViolation = "23505"

// IsUniqueViolation reports whether err is a Postgres unique-constraint
// violation.
//
// Never pre-check for existence instead of calling this: the index is the
// enforcement point, and a SELECT-then-INSERT is racy under concurrency.
func IsUniqueViolation(err error) bool {
	return SQLState(err) == SQLStateUniqueViolation
}

// UniqueConstraint returns the name of the violated constraint, or "".
//
// It distinguishes which uniqueness failed — uq_darkhold_objects_unique_key is a
// duplicate object, darkhold_schemas_key_key is a duplicate content type — which the
// caller needs to produce a useful error message.
func UniqueConstraint(err error) string {
	return errorField(err, 'n')
}

// SQLState returns the five-character SQLSTATE of err, or "".
//
// It handles both drivers on purpose. The standalone binary uses pgdriver, but
// an embedded host hands us its own *bun.DB and may well be running pgx — where
// the error carries a SQLState() method instead. Recognising only pgdriver
// would silently turn every 409 into a 500 for those hosts.
func SQLState(err error) string {
	if err == nil {
		return ""
	}

	var stateful interface{ SQLState() string }
	if errors.As(err, &stateful) {
		return stateful.SQLState()
	}
	return errorField(err, 'C')
}

func errorField(err error, field byte) string {
	if err == nil {
		return ""
	}

	var pgErr pgdriver.Error
	if errors.As(err, &pgErr) {
		return pgErr.Field(field)
	}
	return ""
}
