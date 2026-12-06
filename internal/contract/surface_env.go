package contract

import (
	"io/fs"
)

// NewEnv builds the Env of the user-facing surfaces: a Validator compiled from
// the schema set, the standard Checks and the Derived answers d (nil means
// StoredOnly, a vault without records and catalog).
func NewEnv(schemas fs.FS, d Derived) (Env, error) {
	v, err := NewValidator(schemas)
	if err != nil {
		return Env{}, err
	}
	if d == nil {
		d = StoredOnly{}
	}
	return Env{Validator: v, Checks: NewChecks(), Derived: d}, nil
}
