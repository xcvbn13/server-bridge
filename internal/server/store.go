package server

import (
	"context"
	_ "embed"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed schema.sql
var schemaSQL string

var (
	ErrNotFound     = errors.New("not found")
	ErrInvalid      = errors.New("invalid")
	ErrTokenUsed    = errors.New("join token already used")
	ErrTokenExpired = errors.New("join token expired")
)

type Store struct {
	pool *pgxpool.Pool
}

func NewStore(ctx context.Context, url string) (*Store, error) {
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, err
	}
	if _, err := pool.Exec(ctx, schemaSQL); err != nil {
		pool.Close()
		return nil, err
	}
	return &Store{pool: pool}, nil
}

func (s *Store) Close() { s.pool.Close() }

type User struct {
	ID           string `json:"id"`
	Username     string `json:"username"`
	PasswordHash string `json:"-"`
	Role         string `json:"role"`
}

type Device struct {
	ID           string
	Name         string
	Hostname     string
	OS           string
	OwnerUserID  *string
	OwnerGroupID *string
	LastSeen     *time.Time
}

func (s *Store) CountUsers(ctx context.Context) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `select count(*) from users`).Scan(&n)
	return n, err
}

func (s *Store) CreateUser(ctx context.Context, username, hash, role string) (User, error) {
	u := User{Username: username, PasswordHash: hash, Role: role}
	err := s.pool.QueryRow(ctx,
		`insert into users (username, password_hash, role) values ($1,$2,$3) returning id::text`,
		username, hash, role).Scan(&u.ID)
	return u, err
}

func (s *Store) UserByUsername(ctx context.Context, username string) (User, error) {
	u := User{}
	err := s.pool.QueryRow(ctx,
		`select id::text, username, password_hash, role from users where username=$1`, username).
		Scan(&u.ID, &u.Username, &u.PasswordHash, &u.Role)
	if errors.Is(err, pgx.ErrNoRows) {
		return u, ErrNotFound
	}
	return u, err
}

func (s *Store) UserByID(ctx context.Context, id string) (User, error) {
	u := User{}
	err := s.pool.QueryRow(ctx,
		`select id::text, username, password_hash, role from users where id=$1`, id).
		Scan(&u.ID, &u.Username, &u.PasswordHash, &u.Role)
	if errors.Is(err, pgx.ErrNoRows) {
		return u, ErrNotFound
	}
	return u, err
}

func (s *Store) ListUsers(ctx context.Context) ([]User, error) {
	rows, err := s.pool.Query(ctx, `select id::text, username, role from users order by username`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []User{}
	for rows.Next() {
		var u User
		if err := rows.Scan(&u.ID, &u.Username, &u.Role); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func (s *Store) UpdateUser(ctx context.Context, id, username, role string) error {
	tag, err := s.pool.Exec(ctx, `update users set username=$1, role=$2 where id=$3`, username, role, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

func (s *Store) DeleteUser(ctx context.Context, id string) error {
	tag, err := s.pool.Exec(ctx, `delete from users where id=$1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) UpdatePassword(ctx context.Context, id, hash string) error {
	tag, err := s.pool.Exec(ctx, `update users set password_hash=$1 where id=$2`, hash, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) CountAdmins(ctx context.Context) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `select count(*) from users where role='admin'`).Scan(&n)
	return n, err
}

func (s *Store) CreateSession(ctx context.Context, userID, tokenHash string, expires time.Time) error {
	_, err := s.pool.Exec(ctx,
		`insert into sessions (token_hash, user_id, expires_at) values ($1,$2,$3)`,
		tokenHash, userID, expires)
	return err
}

func (s *Store) UserBySession(ctx context.Context, tokenHash string) (User, error) {
	u := User{}
	err := s.pool.QueryRow(ctx, `
		select u.id::text, u.username, u.password_hash, u.role
		from sessions s join users u on u.id = s.user_id
		where s.token_hash=$1 and s.expires_at > now()`, tokenHash).
		Scan(&u.ID, &u.Username, &u.PasswordHash, &u.Role)
	if errors.Is(err, pgx.ErrNoRows) {
		return u, ErrNotFound
	}
	return u, err
}

func (s *Store) DeleteSession(ctx context.Context, tokenHash string) error {
	_, err := s.pool.Exec(ctx, `delete from sessions where token_hash=$1`, tokenHash)
	return err
}

func (s *Store) CreateJoinToken(ctx context.Context, tokenHash string, ownerUserID, ownerGroupID *string, expires time.Time) error {
	_, err := s.pool.Exec(ctx,
		`insert into join_tokens (token_hash, owner_user_id, owner_group_id, expires_at)
		 values ($1,$2,$3,$4)`, tokenHash, ownerUserID, ownerGroupID, expires)
	return err
}

// EnrollDevice consumes a join token and creates a device under its owner.
func (s *Store) EnrollDevice(ctx context.Context, tokenHash, name, hostname, os, secretHash string) (string, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)

	var ownerUser, ownerGroup *string
	var expires time.Time
	var used *time.Time
	err = tx.QueryRow(ctx,
		`select owner_user_id::text, owner_group_id::text, expires_at, used_at
		 from join_tokens where token_hash=$1 for update`, tokenHash).
		Scan(&ownerUser, &ownerGroup, &expires, &used)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	if used != nil {
		return "", ErrTokenUsed
	}
	if time.Now().After(expires) {
		return "", ErrTokenExpired
	}

	if _, err = tx.Exec(ctx, `update join_tokens set used_at=now() where token_hash=$1`, tokenHash); err != nil {
		return "", err
	}

	var id string
	err = tx.QueryRow(ctx,
		`insert into devices (name, hostname, os, owner_user_id, owner_group_id, secret_hash)
		 values ($1,$2,$3,$4,$5,$6) returning id::text`,
		name, hostname, os, ownerUser, ownerGroup, secretHash).Scan(&id)
	if err != nil {
		return "", err
	}
	return id, tx.Commit(ctx)
}

func (s *Store) DeviceByID(ctx context.Context, id string) (Device, error) {
	return s.scanDevice(s.pool.QueryRow(ctx,
		`select id::text, name, hostname, os, owner_user_id::text, owner_group_id::text, last_seen
		 from devices where id=$1`, id))
}

func (s *Store) DevicesForUser(ctx context.Context, userID string, isAdmin bool) ([]Device, error) {
	rows, err := s.pool.Query(ctx, `
		select id::text, name, hostname, os, owner_user_id::text, owner_group_id::text, last_seen
		from devices
		where $1
		   or owner_user_id = $2
		   or owner_group_id in (select group_id from group_members where user_id=$2)
		order by name`, isAdmin, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Device
	for rows.Next() {
		d, err := s.scanDevice(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) scanDevice(row pgx.Row) (Device, error) {
	d := Device{}
	err := row.Scan(&d.ID, &d.Name, &d.Hostname, &d.OS, &d.OwnerUserID, &d.OwnerGroupID, &d.LastSeen)
	if errors.Is(err, pgx.ErrNoRows) {
		return d, ErrNotFound
	}
	return d, err
}

// CanAccess applies the single RBAC rule used by every stream.
func (s *Store) CanAccess(ctx context.Context, u User, d Device) (bool, error) {
	if u.Role == "admin" || (d.OwnerUserID != nil && *d.OwnerUserID == u.ID) {
		return true, nil
	}
	isMember := false
	if d.OwnerGroupID != nil {
		if err := s.pool.QueryRow(ctx,
			`select exists(select 1 from group_members where group_id=$1 and user_id=$2)`,
			*d.OwnerGroupID, u.ID).Scan(&isMember); err != nil {
			return false, err
		}
	}
	return allowed(u, d, isMember), nil
}

// allowed is the pure RBAC rule: admin, owner-user, or member of owner-group.
func allowed(u User, d Device, isMember bool) bool {
	if u.Role == "admin" {
		return true
	}
	if d.OwnerUserID != nil && *d.OwnerUserID == u.ID {
		return true
	}
	return d.OwnerGroupID != nil && isMember
}

func (s *Store) TouchDevice(ctx context.Context, id string) error {
	_, err := s.pool.Exec(ctx, `update devices set last_seen=now() where id=$1`, id)
	return err
}

func (s *Store) Audit(ctx context.Context, userID, deviceID, action string) {
	_, _ = s.pool.Exec(ctx,
		`insert into audit_log (user_id, device_id, action) values ($1,$2,$3)`,
		userID, deviceID, action)
}

// CanManageDevice allows admin, the personal owner, or the owner of the group
// the device belongs to. Access (CanAccess) and management differ: normal group
// members can use a device but not rename/delete it.
func (s *Store) CanManageDevice(ctx context.Context, u User, d Device) (bool, error) {
	if u.Role == "admin" || (d.OwnerUserID != nil && *d.OwnerUserID == u.ID) {
		return true, nil
	}
	if d.OwnerGroupID != nil {
		return s.IsGroupOwner(ctx, *d.OwnerGroupID, u.ID)
	}
	return false, nil
}

func (s *Store) RenameDevice(ctx context.Context, id, name string) error {
	tag, err := s.pool.Exec(ctx, `update devices set name=$1 where id=$2`, name, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) DeleteDevice(ctx context.Context, id string) error {
	tag, err := s.pool.Exec(ctx, `delete from devices where id=$1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) DeviceSecret(ctx context.Context, id string) (string, error) {
	var h string
	err := s.pool.QueryRow(ctx, `select secret_hash from devices where id=$1`, id).Scan(&h)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	return h, err
}

// --- groups -----------------------------------------------------------------

type Group struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	OwnerID string `json:"owner_id"`
	Members int    `json:"members"`
}

type GroupMember struct {
	ID       string `json:"id"`
	Username string `json:"username"`
	Role     string `json:"role"`
}

func (s *Store) CreateGroup(ctx context.Context, name, ownerID string) (Group, error) {
	g := Group{Name: name, OwnerID: ownerID, Members: 1}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return g, err
	}
	defer tx.Rollback(ctx)
	if err := tx.QueryRow(ctx,
		`insert into groups (name, owner_user_id) values ($1,$2) returning id::text`,
		name, ownerID).Scan(&g.ID); err != nil {
		return g, err
	}
	if _, err := tx.Exec(ctx,
		`insert into group_members (group_id, user_id) values ($1,$2)`, g.ID, ownerID); err != nil {
		return g, err
	}
	return g, tx.Commit(ctx)
}

func (s *Store) GroupsForUser(ctx context.Context, userID string, isAdmin bool) ([]Group, error) {
	rows, err := s.pool.Query(ctx, `
		select g.id::text, g.name, coalesce(g.owner_user_id::text,''), count(gm.user_id)
		from groups g
		left join group_members gm on gm.group_id = g.id
		where $1 or exists (select 1 from group_members x where x.group_id=g.id and x.user_id=$2)
		group by g.id, g.name, g.owner_user_id
		order by g.name`, isAdmin, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Group{}
	for rows.Next() {
		var g Group
		if err := rows.Scan(&g.ID, &g.Name, &g.OwnerID, &g.Members); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func (s *Store) GroupByID(ctx context.Context, id string) (Group, error) {
	g := Group{}
	err := s.pool.QueryRow(ctx,
		`select id::text, name, coalesce(owner_user_id::text,'') from groups where id=$1`, id).
		Scan(&g.ID, &g.Name, &g.OwnerID)
	if errors.Is(err, pgx.ErrNoRows) {
		return g, ErrNotFound
	}
	return g, err
}

func (s *Store) GroupMembers(ctx context.Context, groupID string) ([]GroupMember, error) {
	rows, err := s.pool.Query(ctx, `
		select u.id::text, u.username, u.role
		from group_members gm join users u on u.id = gm.user_id
		where gm.group_id=$1 order by u.username`, groupID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []GroupMember{}
	for rows.Next() {
		var m GroupMember
		if err := rows.Scan(&m.ID, &m.Username, &m.Role); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) AddGroupMemberByUsername(ctx context.Context, groupID, username string) error {
	tag, err := s.pool.Exec(ctx,
		`insert into group_members (group_id, user_id)
		 select $1, id from users where username=$2
		 on conflict do nothing`, groupID, username)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) RemoveGroupMember(ctx context.Context, groupID, userID string) error {
	_, err := s.pool.Exec(ctx,
		`delete from group_members where group_id=$1 and user_id=$2`, groupID, userID)
	return err
}

// MoveDeviceToGroup transfers a personal device to group ownership. The single
// owner column model means a device lives in exactly one place; group members
// then get access through the group.
func (s *Store) MoveDeviceToGroup(ctx context.Context, deviceID, groupID string) error {
	tag, err := s.pool.Exec(ctx,
		`update devices set owner_user_id=null, owner_group_id=$1 where id=$2`, groupID, deviceID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// MoveDeviceToUser takes a group device back under a personal account.
func (s *Store) MoveDeviceToUser(ctx context.Context, deviceID, userID string) error {
	tag, err := s.pool.Exec(ctx,
		`update devices set owner_group_id=null, owner_user_id=$1 where id=$2`, userID, deviceID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) IsGroupMember(ctx context.Context, groupID, userID string) (bool, error) {
	var ok bool
	err := s.pool.QueryRow(ctx,
		`select exists(select 1 from group_members where group_id=$1 and user_id=$2)`,
		groupID, userID).Scan(&ok)
	return ok, err
}

func (s *Store) IsGroupOwner(ctx context.Context, groupID, userID string) (bool, error) {
	var ok bool
	err := s.pool.QueryRow(ctx,
		`select exists(select 1 from groups where id=$1 and owner_user_id=$2)`,
		groupID, userID).Scan(&ok)
	return ok, err
}
