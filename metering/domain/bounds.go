package domain

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Limits on what a caller may name, in bytes and in entries. Every one of these strings is stored, indexed
// or used as a key somewhere. The books cannot index a key past about 2700 bytes, so an unbounded one can
// be debited in the hot tier and then never booked. They are inclusive, and every transport refuses past
// them the same way (ErrInvalid), because the check is here and not in a transport.
//
// MaxIdemKeyBytes is above the longest key the service builds itself: an auto top-up's carries the realm,
// the scope kind and a scope id of up to 256 bytes.
const (
	MaxIdemKeyBytes        = 512
	MaxRateKeyBytes        = 128
	MaxResourceBytes       = 128
	MaxUnitBytes           = 64
	MaxReasonBytes         = 128
	MaxLimitNameBytes      = 64
	MaxSubjectKindBytes    = 64
	MaxSubjectIDBytes      = maxScopeIDLen
	MaxSubjects            = 16
	MaxQuantities          = 32
	MaxAdmitLimits         = 16
	MaxAttributes          = 32 // and Grant.Ref, Transfer.Ref
	MaxAttributeKeyBytes   = 64
	MaxAttributeValueBytes = 1024
)

// checkText refuses a string that is too long, is not UTF-8 or has a control character. The value is never
// echoed: it may be large, and it lands in logs.
func checkText(field, v string, limit int) error {
	if len(v) > limit {
		return fmt.Errorf("%w: %s is at most %d bytes", ErrInvalid, field, limit)
	}
	if !utf8.ValidString(v) || strings.ContainsFunc(v, unicode.IsControl) {
		return fmt.Errorf("%w: %s must be UTF-8 with no control characters", ErrInvalid, field)
	}
	return nil
}

// checkAttributes bounds a free-form string map: an event's attributes, a grant's or a transfer's ref.
func checkAttributes(field string, m map[string]string) error {
	if len(m) > MaxAttributes {
		return fmt.Errorf("%w: at most %d %s entries", ErrInvalid, MaxAttributes, field)
	}
	for k, v := range m {
		if err := checkText(field+" name", k, MaxAttributeKeyBytes); err != nil {
			return err
		}
		if err := checkText(field+" value", v, MaxAttributeValueBytes); err != nil {
			return err
		}
	}
	return nil
}

// checkQuantities bounds the metered dimensions of one event.
func checkQuantities(qs []Quantity) error {
	if len(qs) > MaxQuantities {
		return fmt.Errorf("%w: at most %d quantities", ErrInvalid, MaxQuantities)
	}
	for _, q := range qs {
		if q.Unit == "" {
			return fmt.Errorf("%w: quantity unit is required", ErrInvalid)
		}
		if err := checkText("quantity unit", string(q.Unit), MaxUnitBytes); err != nil {
			return err
		}
		if q.Amount < 0 {
			return fmt.Errorf("%w: quantity %q is negative", ErrInvalid, q.Unit)
		}
	}
	return nil
}
