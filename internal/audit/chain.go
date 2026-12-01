package audit

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// ChainVersion names the canonical encoding a new record's hash covers.
	ChainVersion = 1
	// chainTag opens every version 1 encoding, so a hash cannot be replayed
	// as a hash of another encoding.
	chainTag = "starport.audit.v1"
	// MaxUserAgentBytes bounds the stored User-Agent header.
	MaxUserAgentBytes = 512
	// maxSourceIPBytes bounds the stored client address.
	maxSourceIPBytes = 64
)

// Anchor is a checkpoint the chain starts after. Seq and Hash name the last
// record a prune removed, or zero and empty for the chain origin.
type Anchor struct {
	Seq        int64     `json:"seq"`
	Hash       string    `json:"hash"`
	RowCount   int64     `json:"row_count"`
	Reason     string    `json:"reason"`
	RecordedAt time.Time `json:"recorded_at"`
}

const (
	// anchorPrune marks an anchor a retention prune wrote.
	anchorPrune = "prune"
	// anchorAdopt marks the anchor written when pre-chain records were chained.
	anchorAdopt = "adopt"
)

// Verification is the result of one walk over the chain.
type Verification struct {
	// OK is true when every record links and recomputes.
	OK bool `json:"ok"`
	// Checked counts the records the walk read.
	Checked int64 `json:"checked"`
	// FirstSeq and LastSeq bound the records the walk read.
	FirstSeq int64 `json:"first_seq"`
	LastSeq  int64 `json:"last_seq"`
	// BrokenSeq is the first seq that failed, or zero when OK.
	BrokenSeq int64 `json:"broken_seq,omitempty"`
	// Reason says why BrokenSeq failed.
	Reason string `json:"reason,omitempty"`
	// Anchor is the checkpoint the walk started after, when one exists.
	Anchor *Anchor `json:"anchor,omitempty"`
}

// chainFields is the stored text of one record that its hash covers.
type chainFields struct {
	seq        int64
	prevHash   string
	occurredAt string
	actor      string
	action     string
	subject    string
	outcome    string
	requestID  string
	sourceIP   string
	userAgent  string
}

func fieldsOf(record Record) chainFields {
	return chainFields{
		seq: record.Seq, prevHash: record.PrevHash,
		occurredAt: record.Time.UTC().Format(time.RFC3339Nano),
		actor:      record.Actor, action: record.Action, subject: record.Subject,
		outcome: record.Outcome, requestID: record.RequestID,
		sourceIP: record.SourceIP, userAgent: record.UserAgent,
	}
}

// hash returns the lowercase hex SHA-256 of the version 1 encoding. Each
// field is length-prefixed, so no two field lists share an encoding.
func (f chainFields) hash() string {
	var b strings.Builder
	for _, field := range []string{
		chainTag, strconv.FormatInt(f.seq, 10), f.prevHash, f.occurredAt,
		f.actor, f.action, f.subject, f.outcome, f.requestID, f.sourceIP, f.userAgent,
	} {
		b.WriteString(strconv.Itoa(len(field)))
		b.WriteByte(':')
		b.WriteString(field)
		b.WriteByte(',')
	}
	// codeql[go/weak-sensitive-data-hashing] Integrity hash over audit record fields for the tamper-evident chain; the key name and ID are identifiers, not passwords.
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}

// chainWalk checks records one at a time, in seq order, after an anchor.
type chainWalk struct {
	result   Verification
	prevSeq  int64
	prevHash string
}

func newChainWalk(anchor *Anchor) *chainWalk {
	walk := &chainWalk{result: Verification{OK: true, Anchor: anchor}}
	if anchor != nil {
		walk.prevSeq, walk.prevHash = anchor.Seq, anchor.Hash
	}
	return walk
}

// next checks one record and reports false at the first break.
func (w *chainWalk) next(fields chainFields, stored string, version int) bool {
	if w.result.Checked == 0 {
		w.result.FirstSeq = fields.seq
	}
	w.result.Checked++
	w.result.LastSeq = fields.seq
	switch {
	case fields.seq != w.prevSeq+1:
		return w.fail(w.prevSeq+1, fmt.Sprintf("expected seq %d, found seq %d", w.prevSeq+1, fields.seq))
	case version != ChainVersion:
		return w.fail(fields.seq, fmt.Sprintf("unknown chain version %d", version))
	case fields.prevHash != w.prevHash:
		return w.fail(fields.seq, "prev_hash does not match the previous record")
	case fields.hash() != stored:
		return w.fail(fields.seq, "hash does not match the record content")
	}
	w.prevSeq, w.prevHash = fields.seq, stored
	return true
}

// end checks the last record against the head the store holds.
func (w *chainWalk) end(headSeq int64, headHash string) Verification {
	if !w.result.OK {
		return w.result
	}
	if w.prevSeq != headSeq || w.prevHash != headHash {
		w.fail(w.prevSeq+1, fmt.Sprintf("chain ends at seq %d but the head is seq %d", w.prevSeq, headSeq))
	}
	return w.result
}

func (w *chainWalk) fail(seq int64, reason string) bool {
	w.result.OK, w.result.BrokenSeq, w.result.Reason = false, seq, reason
	return false
}

// VerifyRecords checks exported records, in seq order, after an anchor. A
// nil anchor starts at the chain origin. It cannot see records after the
// last one, so a check against the live head needs Repository.Verify.
func VerifyRecords(anchor *Anchor, records []Record) Verification {
	walk := newChainWalk(anchor)
	for _, record := range records {
		if !walk.next(fieldsOf(record), record.Hash, record.ChainVersion) {
			break
		}
	}
	return walk.result
}

// boundText makes a value valid UTF-8 and cuts it to at most limit bytes on
// a character boundary.
func boundText(value string, limit int) string {
	value = strings.ToValidUTF8(value, "�")
	if len(value) <= limit {
		return value
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(value[cut]) {
		cut--
	}
	return value[:cut]
}
