package cache

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

// AbsoluteStringState is one idempotent Redis string replacement.
type AbsoluteStringState struct {
	Key       string `json:"key"`
	Value     []byte `json:"value"`
	TTLMillis int64  `json:"ttl_millis"`
}

// AbsoluteHashState is one idempotent Redis hash replacement for the fields
// owned by this service. DeleteFields makes nullable fields absolute as well.
type AbsoluteHashState struct {
	Key          string            `json:"key"`
	Values       map[string]string `json:"values"`
	DeleteFields []string          `json:"delete_fields,omitempty"`
	TTLMillis    int64             `json:"ttl_millis"`
}

// StatePublication is the complete absolute Redis state produced by one
// translated batch. It is safe to serialize and replay after a restart.
type StatePublication struct {
	Strings []AbsoluteStringState `json:"strings,omitempty"`
	Hashes  []AbsoluteHashState   `json:"hashes,omitempty"`
}

// Validate rejects malformed or out-of-scope Redis mutations before a
// persisted recovery record can be replayed.
func (p StatePublication) Validate() error {
	seen := make(map[string]struct{}, len(p.Strings)+len(p.Hashes))
	for _, state := range p.Strings {
		if _, exists := seen[state.Key]; exists {
			return fmt.Errorf("duplicate Redis publication key %q", state.Key)
		}
		seen[state.Key] = struct{}{}
		if state.TTLMillis <= 0 || len(state.Value) == 0 {
			return fmt.Errorf("Redis string publication %q has no value or TTL", state.Key)
		}
		parts := strings.Split(state.Key, ":")
		switch {
		case len(parts) == 4 && parts[0] == ActionKeyPrefix && parts[1] == actionKeyVersion:
			actionType, typeErr := strconv.Atoi(parts[2])
			entry, valid := parseActionCacheValue(string(state.Value))
			if typeErr != nil || actionType <= 0 || !valid || entry.Type != actionType || actionIdentityKey(entry.Name, entry.Type) != state.Key {
				return fmt.Errorf("invalid action publication value in %q", state.Key)
			}
		case len(parts) == 4 && parts[0] == VisitKeyPrefix:
			siteID, siteErr := strconv.ParseInt(parts[1], 10, 64)
			if siteErr != nil || siteID <= 0 || parts[2] == "" {
				return fmt.Errorf("invalid visit publication key %q", state.Key)
			}
			if _, err := time.Parse("2006-01-02", parts[3]); err != nil {
				return fmt.Errorf("invalid visit publication date in %q", state.Key)
			}
			var visit VisitState
			if err := json.Unmarshal(state.Value, &visit); err != nil {
				return fmt.Errorf("invalid visit publication value in %q: %w", state.Key, err)
			}
			if visit.IDVisit <= 0 || visit.SiteID != siteID || visit.VisitorID != parts[2] {
				return fmt.Errorf("visit publication identity mismatch in %q", state.Key)
			}
		default:
			return fmt.Errorf("Redis string publication key %q is outside the supported state", state.Key)
		}
	}
	for _, state := range p.Hashes {
		if _, exists := seen[state.Key]; exists {
			return fmt.Errorf("duplicate Redis publication key %q", state.Key)
		}
		seen[state.Key] = struct{}{}
		parts := strings.Split(state.Key, ":")
		var siteID int64
		var siteErr error
		if len(parts) == 3 {
			siteID, siteErr = strconv.ParseInt(parts[1], 10, 64)
		}
		if len(parts) != 3 || parts[0] != "vp" || siteErr != nil || siteID <= 0 || parts[2] == "" || state.TTLMillis <= 0 {
			return fmt.Errorf("invalid visitor-profile publication %q", state.Key)
		}
		allowedFields := map[string]bool{
			fieldFirstVisitTime: true,
			fieldLastVisitTime:  true,
			fieldLastOrderTime:  true,
			fieldTotalVisits:    true,
		}
		for field, value := range state.Values {
			if !allowedFields[field] {
				return fmt.Errorf("unsupported visitor-profile field %q", field)
			}
			if _, err := strconv.ParseInt(value, 10, 64); err != nil {
				return fmt.Errorf("invalid visitor-profile value for %q", field)
			}
		}
		for _, field := range state.DeleteFields {
			if field != fieldLastOrderTime {
				return fmt.Errorf("unsupported visitor-profile deletion %q", field)
			}
		}
	}
	return nil
}

// MergeStatePublications combines independently produced absolute snapshots.
func MergeStatePublications(publications ...StatePublication) StatePublication {
	var merged StatePublication
	for _, publication := range publications {
		merged.Strings = append(merged.Strings, publication.Strings...)
		merged.Hashes = append(merged.Hashes, publication.Hashes...)
	}
	sort.Slice(merged.Strings, func(left, right int) bool {
		return merged.Strings[left].Key < merged.Strings[right].Key
	})
	sort.Slice(merged.Hashes, func(left, right int) bool {
		return merged.Hashes[left].Key < merged.Hashes[right].Key
	})
	return merged
}

// Queue appends the complete absolute publication to an existing Redis
// transaction pipeline. The caller owns EXEC and any companion command such
// as deleting a recovery record.
func (p StatePublication) Queue(ctx context.Context, pipe redis.Pipeliner) {
	for _, state := range p.Strings {
		pipe.Set(ctx, state.Key, state.Value, milliseconds(state.TTLMillis))
	}
	for _, state := range p.Hashes {
		if len(state.Values) > 0 {
			pipe.HSet(ctx, state.Key, state.Values)
		}
		if len(state.DeleteFields) > 0 {
			pipe.HDel(ctx, state.Key, state.DeleteFields...)
		}
		if state.TTLMillis > 0 {
			pipe.Expire(ctx, state.Key, milliseconds(state.TTLMillis))
		}
	}
}

// Matches verifies the values owned by this publication. It is used only to
// resolve an uncertain MULTI/EXEC response after the recovery record vanished;
// TTLs are intentionally excluded because they count down after publication.
func (p StatePublication) Matches(ctx context.Context, client *redis.Client) (bool, error) {
	if client == nil {
		return false, fmt.Errorf("Redis client is nil")
	}
	type stringCheck struct {
		state AbsoluteStringState
		cmd   *redis.StringCmd
	}
	type hashValueCheck struct {
		want string
		cmd  *redis.StringCmd
	}
	type hashDeleteCheck struct {
		cmd *redis.BoolCmd
	}
	pipe := client.Pipeline()
	stringsToCheck := make([]stringCheck, 0, len(p.Strings))
	var valuesToCheck []hashValueCheck
	var deletesToCheck []hashDeleteCheck
	for _, state := range p.Strings {
		stringsToCheck = append(stringsToCheck, stringCheck{state: state, cmd: pipe.Get(ctx, state.Key)})
	}
	for _, state := range p.Hashes {
		for field, value := range state.Values {
			valuesToCheck = append(valuesToCheck, hashValueCheck{want: value, cmd: pipe.HGet(ctx, state.Key, field)})
		}
		for _, field := range state.DeleteFields {
			deletesToCheck = append(deletesToCheck, hashDeleteCheck{cmd: pipe.HExists(ctx, state.Key, field)})
		}
	}
	_, err := pipe.Exec(ctx)
	if err != nil && !errors.Is(err, redis.Nil) {
		return false, fmt.Errorf("read absolute Redis publication: %w", err)
	}
	for _, check := range stringsToCheck {
		got, getErr := check.cmd.Bytes()
		if getErr != nil || !bytes.Equal(got, check.state.Value) {
			return false, nil
		}
	}
	for _, check := range valuesToCheck {
		got, getErr := check.cmd.Result()
		if getErr != nil || got != check.want {
			return false, nil
		}
	}
	for _, check := range deletesToCheck {
		exists, existsErr := check.cmd.Result()
		if existsErr != nil || exists {
			return false, nil
		}
	}
	return true, nil
}

// StatePublication freezes the Redis mappings that become visible only after
// their corresponding action rows are durable.
func (c *ActionCache) StatePublication(entries []*ActionEntry) StatePublication {
	if c == nil || len(entries) == 0 {
		return StatePublication{}
	}
	publication := StatePublication{
		Strings: make([]AbsoluteStringState, 0, len(entries)),
	}
	seen := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		if entry == nil || (!entry.IsNew && !entry.NeedsPublish) {
			continue
		}
		key := actionIdentityKey(entry.Name, entry.Type)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		publication.Strings = append(publication.Strings, AbsoluteStringState{
			Key: key,
			Value: []byte(encodeActionCacheValue(actionCacheValue{
				ID:   entry.ID,
				Name: entry.Name,
				Type: entry.Type,
			})),
			TTLMillis: c.ttl.Milliseconds(),
		})
	}
	sort.Slice(publication.Strings, func(left, right int) bool {
		return publication.Strings[left].Key < publication.Strings[right].Key
	})
	return publication
}

// StatePublication freezes final visit and visitor-profile values without
// exposing them to Redis.
func (b *VisitBatch) StatePublication() (StatePublication, error) {
	if b == nil || b.store == nil {
		return StatePublication{}, nil
	}
	publication := StatePublication{
		Strings: make([]AbsoluteStringState, 0, len(b.states)),
		Hashes:  make([]AbsoluteHashState, 0, len(b.profiles)),
	}
	for key, state := range b.states {
		data, err := json.Marshal(state)
		if err != nil {
			return StatePublication{}, fmt.Errorf("marshal visit state: %w", err)
		}
		publication.Strings = append(publication.Strings, AbsoluteStringState{
			Key:       key,
			Value:     data,
			TTLMillis: b.store.visitTimeout.Milliseconds(),
		})
	}
	if b.store.visitorProfileStore != nil {
		for identity, profile := range b.profiles {
			state := AbsoluteHashState{
				Key: b.store.visitorProfileStore.visitorProfileKey(identity.siteID, identity.visitorID),
				Values: map[string]string{
					fieldFirstVisitTime: strconv.FormatInt(profile.FirstVisitTime.Unix(), 10),
					fieldLastVisitTime:  strconv.FormatInt(profile.LastVisitTime.Unix(), 10),
					fieldTotalVisits:    strconv.Itoa(profile.TotalVisits),
				},
				TTLMillis: b.store.visitorProfileStore.ttl.Milliseconds(),
			}
			if profile.LastOrderTime == nil {
				state.DeleteFields = []string{fieldLastOrderTime}
			} else {
				state.Values[fieldLastOrderTime] = strconv.FormatInt(profile.LastOrderTime.Unix(), 10)
			}
			publication.Hashes = append(publication.Hashes, state)
		}
	}
	sort.Slice(publication.Strings, func(left, right int) bool {
		return publication.Strings[left].Key < publication.Strings[right].Key
	})
	sort.Slice(publication.Hashes, func(left, right int) bool {
		return publication.Hashes[left].Key < publication.Hashes[right].Key
	})
	return publication, nil
}

func milliseconds(value int64) time.Duration {
	if value <= 0 {
		return 0
	}
	return time.Duration(value) * time.Millisecond
}
