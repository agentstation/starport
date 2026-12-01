-- The audit chain makes the trail tamper-evident. Each record stores its
-- position (seq), the hash of the record before it (prev_hash), and its own
-- hash over a versioned encoding of every field (chain_version names the
-- encoding). A seq of 0 marks a record written before the chain existed.
-- The gateway chains those records once, in id order, the first time it
-- locks the chain head.
--
-- source_ip and user_agent name where an HTTP mutation came from. They are
-- empty for a write without a request.
--
-- MySQL auto-commits DDL and has no ADD COLUMN IF NOT EXISTS. One ALTER
-- adds every column and the index, so a retry after a failure either finds
-- all of them or none. A duplicate column on the retry means the ALTER
-- landed: record the migration by hand, then start the gateway again.
ALTER TABLE audit_log
    ADD COLUMN seq BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN prev_hash VARCHAR(64) NOT NULL DEFAULT '',
    ADD COLUMN hash VARCHAR(64) NOT NULL DEFAULT '',
    ADD COLUMN chain_version INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN source_ip VARCHAR(64) NOT NULL DEFAULT '',
    ADD COLUMN user_agent VARCHAR(512) NOT NULL DEFAULT '',
    ADD INDEX audit_log_seq (seq);

-- The head is one row (id 1) that every append locks first. It holds the
-- newest seq and hash, so a deletion of the newest records is visible.
-- adopted records that the pre-chain records were chained. The gateway
-- creates the row on first use, so a fresh store stays empty.
CREATE TABLE IF NOT EXISTS audit_chain_head (
    id INTEGER PRIMARY KEY,
    seq BIGINT NOT NULL,
    hash VARCHAR(64) NOT NULL,
    adopted INTEGER NOT NULL
) ENGINE=InnoDB;

-- An anchor records a checkpoint the chain may start after: a retention
-- prune (the seq and hash of the last pruned record and how many records
-- it removed) or the adoption of pre-chain records. Verification starts
-- after the newest anchor.
CREATE TABLE IF NOT EXISTS audit_chain_anchors (
    seq BIGINT PRIMARY KEY,
    hash VARCHAR(64) NOT NULL,
    row_count BIGINT NOT NULL,
    reason VARCHAR(32) NOT NULL,
    recorded_at VARCHAR(64) NOT NULL
) ENGINE=InnoDB;
