package service

import (
	"context"

	apperr "github.com/fize/kumquat/apiserver/pkg/errors"
	"gorm.io/gorm"
)

// errOutOfScope is the HTTP-mapped (403) form of ErrForbidden used by the
// administrative services; errors.Is(err, ErrForbidden) still matches.
func errOutOfScope() error {
	return apperr.Wrap(apperr.CodeForbidden, ErrForbidden.Error(), ErrForbidden)
}

// moduleInScope reports whether the internal module ID lies inside the
// principal's module subtree. Admins are unscoped.
func moduleInScope(ctx context.Context, db *gorm.DB, p Principal, moduleID uint) (bool, error) {
	if p.Admin {
		return true, nil
	}
	ids, err := scopedModuleIDs(db.WithContext(ctx), p)
	if err != nil {
		return false, err
	}
	for _, id := range ids {
		if id == moduleID {
			return true, nil
		}
	}
	return false, nil
}

// requireModuleInScope returns a 403 error when the module is outside the
// principal's subtree. A nil module is only acceptable for admins.
func requireModuleInScope(ctx context.Context, db *gorm.DB, p Principal, moduleID *uint) error {
	if p.Admin {
		return nil
	}
	if moduleID == nil {
		return errOutOfScope()
	}
	ok, err := moduleInScope(ctx, db, p, *moduleID)
	if err != nil {
		return apperr.WrapCode(apperr.CodeInternal, err)
	}
	if !ok {
		return errOutOfScope()
	}
	return nil
}
