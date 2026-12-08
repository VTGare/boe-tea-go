CREATE TABLE reposts (
	guild_id TEXT NOT NULL,
	channel_id TEXT NOT NULL,
	source_key TEXT NOT NULL,
	url TEXT NOT NULL,
	message_id TEXT NOT NULL,
	posted_at TIMESTAMPTZ NOT NULL,
	expires_at TIMESTAMPTZ NOT NULL,
	PRIMARY KEY (channel_id, source_key)
);

CREATE INDEX reposts_guild_source_idx ON reposts (guild_id, source_key, expires_at DESC);
CREATE INDEX reposts_channel_message_idx ON reposts (channel_id, message_id);
CREATE INDEX reposts_expires_at_idx ON reposts (expires_at);

ALTER TABLE guilds
	ADD COLUMN repost_scope TEXT NOT NULL DEFAULT 'channel'
		CONSTRAINT guilds_repost_scope_check CHECK (repost_scope IN ('channel', 'server'));
