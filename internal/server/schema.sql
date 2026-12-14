-- Server Bridge schema. Idempotent; run on every server start.
create extension if not exists pgcrypto;

create table if not exists users (
    id            uuid primary key default gen_random_uuid(),
    username      text not null unique,
    password_hash text not null,
    role          text not null default 'user' check (role in ('admin', 'user')),
    created_at    timestamptz not null default now()
);
-- pre-0.2 databases used "email"; rename in place, idempotent.
do $$
begin
    alter table users rename column email to username;
exception
    when undefined_column then null; -- fresh table or already renamed
end $$;

create table if not exists sessions (
    token_hash text primary key,
    user_id    uuid not null references users(id) on delete cascade,
    expires_at timestamptz not null,
    created_at timestamptz not null default now()
);

create table if not exists groups (
    id         uuid primary key default gen_random_uuid(),
    name       text not null,
    created_at timestamptz not null default now()
);
-- added after the first release; idempotent for existing databases.
alter table groups add column if not exists owner_user_id uuid references users(id) on delete cascade;

create table if not exists group_members (
    group_id uuid not null references groups(id) on delete cascade,
    user_id  uuid not null references users(id) on delete cascade,
    primary key (group_id, user_id)
);

create table if not exists devices (
    id              uuid primary key default gen_random_uuid(),
    name            text not null,
    hostname        text not null default '',
    os              text not null default '',
    owner_user_id   uuid references users(id) on delete cascade,
    owner_group_id  uuid references groups(id) on delete cascade,
    secret_hash     text not null,
    last_seen       timestamptz,
    created_at      timestamptz not null default now(),
    check ((owner_user_id is null) <> (owner_group_id is null))
);

create table if not exists join_tokens (
    id             uuid primary key default gen_random_uuid(),
    token_hash     text not null unique,
    owner_user_id  uuid references users(id) on delete cascade,
    owner_group_id uuid references groups(id) on delete cascade,
    expires_at     timestamptz not null,
    used_at        timestamptz,
    created_at     timestamptz not null default now(),
    check ((owner_user_id is null) <> (owner_group_id is null))
);

create table if not exists audit_log (
    id        bigserial primary key,
    user_id   uuid references users(id) on delete set null,
    device_id uuid references devices(id) on delete set null,
    action    text not null,
    ts        timestamptz not null default now()
);
