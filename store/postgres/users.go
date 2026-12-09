package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/VTGare/boe-tea-go/store"
	"github.com/jackc/pgx/v5/pgxpool"
)

var errNilGroup = errors.New("crosspost group is nil")

type userStore struct {
	pool *pgxpool.Pool
}

func (u *userStore) User(ctx context.Context, userID string) (*store.User, error) {
	if userID == "" {
		return nil, store.ErrUserNotFound
	}

	// Read first: the user almost always exists, so this is one round trip.
	user, err := u.loadUser(ctx, userID)
	if !errors.Is(err, store.ErrUserNotFound) {
		return user, err
	}

	def := store.DefaultUser(userID)

	_, err = u.pool.Exec(ctx, `INSERT INTO users (id, dm, crosspost, ignore, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6) ON CONFLICT (id) DO NOTHING`,
		def.ID, def.DM, def.Crosspost, def.Ignore, def.CreatedAt, def.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}

	return u.loadUser(ctx, userID)
}

func (u *userStore) CreateUser(ctx context.Context, id string) (*store.User, error) {
	if id == "" {
		return nil, store.ErrUserNotFound
	}

	user := store.DefaultUser(id)

	_, err := u.pool.Exec(ctx, `INSERT INTO users (id, dm, crosspost, ignore, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6)`,
		user.ID, user.DM, user.Crosspost, user.Ignore, user.CreatedAt, user.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}

	user.Groups = make([]*store.Group, 0)

	return user, nil
}

func (u *userStore) UpdateUser(ctx context.Context, user *store.User) (*store.User, error) {
	if user == nil || user.ID == "" {
		return nil, store.ErrUserNotFound
	}

	user.UpdatedAt = time.Now().UTC()

	tag, err := u.pool.Exec(ctx, `UPDATE users SET dm=$2, crosspost=$3, ignore=$4, updated_at=$5 WHERE id=$1`,
		user.ID, user.DM, user.Crosspost, user.Ignore, user.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}

	if tag.RowsAffected() == 0 {
		return nil, store.ErrUserNotFound
	}

	return u.loadUser(ctx, user.ID)
}

func (u *userStore) CreateCrosspostGroup(ctx context.Context, userID string, group *store.Group) (*store.User, error) {
	if group == nil {
		return nil, errNilGroup
	}

	children := group.Children
	if children == nil {
		children = make([]string, 0)
	}

	_, err := u.pool.Exec(ctx, `INSERT INTO user_groups (user_id, name, parent, is_pair, children)
		VALUES ($1,$2,$3,FALSE,$4)`,
		userID, group.Name, group.Parent, children,
	)
	if err != nil {
		if isUniqueViolation(err) {
			return nil, store.ErrGroupAlreadyExists
		}

		return nil, err
	}

	return u.loadUser(ctx, userID)
}

func (u *userStore) CreateCrosspostPair(ctx context.Context, userID string, pair *store.Group) (*store.User, error) {
	if pair == nil {
		return nil, errNilGroup
	}

	children := pair.Children
	if children == nil {
		children = make([]string, 0)
	}

	_, err := u.pool.Exec(ctx, `INSERT INTO user_groups (user_id, name, parent, is_pair, children)
		VALUES ($1,$2,'',TRUE,$3)`,
		userID, pair.Name, children,
	)
	if err != nil {
		if isUniqueViolation(err) {
			return nil, store.ErrGroupAlreadyExists
		}

		return nil, err
	}

	return u.loadUser(ctx, userID)
}

func (u *userStore) DeleteCrosspostGroup(ctx context.Context, userID, group string) (*store.User, error) {
	tag, err := u.pool.Exec(ctx, `DELETE FROM user_groups WHERE user_id=$1 AND name=$2`, userID, group)
	if err != nil {
		return nil, err
	}

	if tag.RowsAffected() == 0 {
		return nil, store.ErrGroupNotFound
	}

	return u.loadUser(ctx, userID)
}

func (u *userStore) RenameCrosspostGroup(ctx context.Context, userID, group, rename string) (*store.User, error) {
	tag, err := u.pool.Exec(ctx, `UPDATE user_groups SET name=$3 WHERE user_id=$1 AND name=$2`, userID, group, rename)
	if err != nil {
		if isUniqueViolation(err) {
			return nil, store.ErrGroupAlreadyExists
		}

		return nil, err
	}

	if tag.RowsAffected() == 0 {
		return nil, store.ErrGroupNotFound
	}

	return u.loadUser(ctx, userID)
}

func (u *userStore) AddCrosspostChannel(ctx context.Context, userID, group, child string) (*store.User, error) {
	tag, err := u.pool.Exec(ctx, `UPDATE user_groups
		SET children = CASE
			WHEN $3 = ANY(children) THEN children
			ELSE children || $3::text
		END
		WHERE user_id = $1 AND name = $2`, userID, group, child,
	)
	if err != nil {
		return nil, err
	}

	if tag.RowsAffected() == 0 {
		return nil, u.missingGroupErr(ctx, userID)
	}

	return u.loadUser(ctx, userID)
}

func (u *userStore) DeleteCrosspostChannel(ctx context.Context, userID, group, child string) (*store.User, error) {
	tag, err := u.pool.Exec(ctx, `UPDATE user_groups SET children = array_remove(children, $3)
		WHERE user_id = $1 AND name = $2`, userID, group, child,
	)
	if err != nil {
		return nil, err
	}

	if tag.RowsAffected() == 0 {
		return nil, u.missingGroupErr(ctx, userID)
	}

	return u.loadUser(ctx, userID)
}

func (u *userStore) missingGroupErr(ctx context.Context, userID string) error {
	var exists bool
	if err := u.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE id = $1)`, userID).Scan(&exists); err != nil {
		return err
	}

	if !exists {
		return store.ErrUserNotFound
	}

	return store.ErrGroupNotFound
}

func (u *userStore) EditCrosspostParent(ctx context.Context, userID, group, parent string) (*store.User, error) {
	tag, err := u.pool.Exec(ctx, `UPDATE user_groups SET parent=$3 WHERE user_id=$1 AND name=$2`, userID, group, parent)
	if err != nil {
		return nil, err
	}

	if tag.RowsAffected() == 0 {
		return nil, store.ErrGroupNotFound
	}

	return u.loadUser(ctx, userID)
}

func (u *userStore) loadUser(ctx context.Context, userID string) (*store.User, error) {
	rows, err := u.pool.Query(ctx, `SELECT u.id, u.dm, u.crosspost, u.ignore, u.created_at, u.updated_at,
		g.name, g.parent, g.is_pair, g.children
		FROM users u LEFT JOIN user_groups g ON g.user_id = u.id
		WHERE u.id = $1 ORDER BY g.name`, userID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	user := &store.User{Groups: make([]*store.Group, 0)}

	for rows.Next() {
		var (
			groupName *string
			parent    *string
			isPair    *bool
			children  []string
		)

		if err := rows.Scan(&user.ID, &user.DM, &user.Crosspost, &user.Ignore, &user.CreatedAt, &user.UpdatedAt,
			&groupName, &parent, &isPair, &children,
		); err != nil {
			return nil, fmt.Errorf("failed to scan user: %w", err)
		}

		if groupName == nil {
			continue
		}

		group := &store.Group{Name: *groupName}
		if parent != nil {
			group.Parent = *parent
		}

		if isPair != nil {
			group.IsPair = *isPair
		}

		group.Children = children
		if group.Children == nil {
			group.Children = make([]string, 0)
		}

		user.Groups = append(user.Groups, group)
	}

	if err := rows.Err(); err != nil {
		return nil, err
	}

	if user.ID == "" {
		return nil, store.ErrUserNotFound
	}

	return user, nil
}
