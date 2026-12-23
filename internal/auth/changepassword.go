package auth

import (
	"context"
	"database/sql"

	"github.com/yikkrrtykj/monitor-autoconfig/internal/apperr"
)

// ChangePassword sets the password of the signed-in user, who gives the
// current one again: an unlocked computer is not enough to take the account
// over. Attempts count against the same budget as signing in. Every other
// session of the user ends; the one that asked goes on.
func (s *Service) ChangePassword(ctx context.Context, p Principal, current, next, client string) error {
	if p.Kind != "user" || p.SessionID == "" {
		return apperr.New(apperr.CodeForbidden, "only a user has a password")
	}
	if len(current) > 1024 {
		return errWrongPassword
	}
	if err := ValidatePassword(next); err != nil {
		return apperr.Reasoned(apperr.CodeBadRequest, "password_too_short", err.Error(), map[string]any{"min": MinPasswordLength})
	}
	now := s.now()
	var username, old string
	if err := s.store.Reader().QueryRowContext(ctx, `SELECT username, password_hash FROM principals WHERE id=? AND kind='user' AND disabled=0`, p.ID).Scan(&username, &old); err != nil {
		return err
	}
	budget := s.guard.budgetKey(username, true, ClientKey(client), now)
	if s.guard.reserve(budget, true, now) != reserveOK {
		return ErrLoginRateLimited
	}
	release, ok := s.guard.acquireHash(ctx)
	if !ok {
		s.guard.cancel(budget, true)
		return ErrLoginRateLimited
	}
	valid := CheckPassword(old, current)
	s.guard.finish(budget, true, valid, s.now())
	var hash string
	var err error
	if valid {
		hash, err = HashPassword(next, s.opts.PasswordIterations)
	}
	release()
	if err != nil {
		return err
	}
	if !valid {
		if err := s.Audit(ctx, p.ID, "", "user.password", p.ID, "failure", map[string]any{"client": ClientKey(client)}); err != nil {
			return err
		}
		return errWrongPassword
	}
	return s.setPassword(ctx, p.ID, p.ID, old, hash, p.SessionID)
}

var errWrongPassword = apperr.Reasoned(apperr.CodeBadRequest, "password_wrong", "the current password is wrong", nil)

// ResetPassword sets the password of username without the old one, for a
// person with access to the server itself (the command line). Every session
// of the user ends.
func (s *Service) ResetPassword(ctx context.Context, actor, username, next string) error {
	id, err := s.UserByName(ctx, username)
	if err != nil {
		return err
	}
	if err := ValidatePassword(next); err != nil {
		return apperr.Wrap(apperr.CodeBadRequest, err.Error(), err)
	}
	hash, err := HashPassword(next, s.opts.PasswordIterations)
	if err != nil {
		return err
	}
	return s.setPassword(ctx, actor, id, "", hash, "")
}

// setPassword stores hash and ends the user's sessions but keep. old, when
// given, must still be the stored hash: of two changes at once one wins.
func (s *Service) setPassword(ctx context.Context, actor, id, old, hash, keep string) error {
	return s.store.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE principals SET password_hash=? WHERE id=? AND kind='user' AND (?='' OR password_hash=?)`, hash, id, old, old)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return apperr.New(apperr.CodeConflict, "the password was changed meanwhile")
		}
		if _, err := tx.ExecContext(ctx, `UPDATE sessions SET revoked_at=? WHERE principal_id=? AND revoked_at IS NULL AND id_hash<>?`, stamp(s.now()), id, keep); err != nil {
			return err
		}
		return appendAudit(ctx, tx, s.now(), actor, "", "user.password", id, "success", nil)
	})
}
