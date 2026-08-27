package cache

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/beneo/matomo-receiver/internal/idgen"
	"github.com/redis/go-redis/v9"
)

// VisitBatch owns the in-memory visit and visitor-profile working state for
// one translated batch. Reads observe the last published Redis state; writes
// remain private until Publish is called after storage succeeds.
type VisitBatch struct {
	store             *VisitStateStore
	states            map[string]*VisitState
	stateCandidates   map[string]*VisitState
	stateLoaded       map[string]struct{}
	profiles          map[visitorProfileIdentity]*VisitorProfile
	profileCandidates map[visitorProfileIdentity]*VisitorProfile
	profileLoaded     map[visitorProfileIdentity]struct{}
}

type visitorProfileIdentity struct {
	siteID    int64
	visitorID string
}

// BeginBatch starts an isolated visit-state translation batch.
func (s *VisitStateStore) BeginBatch() *VisitBatch {
	return &VisitBatch{
		store:             s,
		states:            make(map[string]*VisitState),
		stateCandidates:   make(map[string]*VisitState),
		stateLoaded:       make(map[string]struct{}),
		profiles:          make(map[visitorProfileIdentity]*VisitorProfile),
		profileCandidates: make(map[visitorProfileIdentity]*VisitorProfile),
		profileLoaded:     make(map[visitorProfileIdentity]struct{}),
	}
}

// Prefetch loads every cold visit and visitor-profile candidate with one Redis
// pipeline. Translation remains ordered and private in memory; this only
// removes per-visitor network round trips from the Worker hot path.
func (b *VisitBatch) Prefetch(ctx context.Context, requests []VisitRequest) error {
	if b == nil || b.store == nil || b.store.redis == nil {
		return fmt.Errorf("visit batch store is required")
	}
	if len(requests) == 0 {
		return nil
	}

	visitKeys := make([]string, 0, len(requests))
	profileIdentities := make([]visitorProfileIdentity, 0, len(requests))
	seenVisits := make(map[string]struct{}, len(requests))
	seenProfiles := make(map[visitorProfileIdentity]struct{}, len(requests))
	for _, request := range requests {
		if request.SiteID <= 0 || request.VisitorID == "" || request.EventTime.IsZero() {
			return fmt.Errorf("invalid visit prefetch request")
		}
		key := visitKey(request.SiteID, request.VisitorID, request.EventTime)
		if _, dirty := b.states[key]; !dirty {
			if _, loaded := b.stateLoaded[key]; !loaded {
				if _, seen := seenVisits[key]; !seen {
					seenVisits[key] = struct{}{}
					visitKeys = append(visitKeys, key)
				}
			}
		}
		if b.store.visitorProfileStore == nil {
			continue
		}
		identity := visitorProfileIdentity{siteID: request.SiteID, visitorID: request.VisitorID}
		if _, dirty := b.profiles[identity]; dirty {
			continue
		}
		if _, loaded := b.profileLoaded[identity]; loaded {
			continue
		}
		if _, seen := seenProfiles[identity]; !seen {
			seenProfiles[identity] = struct{}{}
			profileIdentities = append(profileIdentities, identity)
		}
	}
	if len(visitKeys) == 0 && len(profileIdentities) == 0 {
		return nil
	}

	sort.Strings(visitKeys)
	sort.Slice(profileIdentities, func(i, j int) bool {
		if profileIdentities[i].siteID != profileIdentities[j].siteID {
			return profileIdentities[i].siteID < profileIdentities[j].siteID
		}
		return profileIdentities[i].visitorID < profileIdentities[j].visitorID
	})

	pipe := b.store.redis.Pipeline()
	visitCommands := make([]*redis.StringCmd, len(visitKeys))
	for i, key := range visitKeys {
		visitCommands[i] = pipe.Get(ctx, key)
	}
	profileCommands := make([]*redis.MapStringStringCmd, len(profileIdentities))
	for i, identity := range profileIdentities {
		key := b.store.visitorProfileStore.visitorProfileKey(identity.siteID, identity.visitorID)
		profileCommands[i] = pipe.HGetAll(ctx, key)
	}
	if _, err := pipe.Exec(ctx); err != nil && !errors.Is(err, redis.Nil) {
		return fmt.Errorf("prefetch visit batch: %w", err)
	}

	loadedStates := make(map[string]*VisitState, len(visitKeys))
	for i, command := range visitCommands {
		data, err := command.Bytes()
		if errors.Is(err, redis.Nil) {
			loadedStates[visitKeys[i]] = nil
			continue
		}
		if err != nil {
			return fmt.Errorf("prefetch visit %s: %w", visitKeys[i], err)
		}
		state := &VisitState{}
		if err := json.Unmarshal(data, state); err != nil {
			return fmt.Errorf("decode prefetched visit %s: %w", visitKeys[i], err)
		}
		loadedStates[visitKeys[i]] = state
	}
	loadedProfiles := make(map[visitorProfileIdentity]*VisitorProfile, len(profileIdentities))
	for i, command := range profileCommands {
		data, err := command.Result()
		if err != nil {
			return fmt.Errorf("prefetch visitor profile: %w", err)
		}
		identity := profileIdentities[i]
		if len(data) == 0 {
			loadedProfiles[identity] = nil
			continue
		}
		loadedProfiles[identity] = b.store.visitorProfileStore.parseProfile(
			identity.siteID,
			identity.visitorID,
			data,
		)
	}

	for key, state := range loadedStates {
		b.stateCandidates[key] = state
		b.stateLoaded[key] = struct{}{}
	}
	for identity, profile := range loadedProfiles {
		b.profileCandidates[identity] = profile
		b.profileLoaded[identity] = struct{}{}
	}
	return nil
}

// GetOrCreate returns Worker-owned state. Multiple hits for the same visit in
// this batch observe each other's in-memory changes without exposing them to
// Redis.
func (b *VisitBatch) GetOrCreate(
	ctx context.Context,
	siteID int64,
	visitorID string,
	userID string,
	eventTime time.Time,
	isEvent bool,
	forceNewVisit bool,
	recordsAction bool,
) (*VisitState, bool, error) {
	key := visitKey(siteID, visitorID, eventTime)
	state, found := b.states[key]
	if !found {
		if _, loaded := b.stateLoaded[key]; loaded {
			state = b.stateCandidates[key]
		} else {
			var err error
			state, err = b.store.Get(ctx, siteID, visitorID, eventTime)
			if errors.Is(err, redis.Nil) {
				state = nil
			} else if err != nil {
				return nil, false, fmt.Errorf("load visit candidate: %w", err)
			}
			b.stateCandidates[key] = state
			b.stateLoaded[key] = struct{}{}
		}
	}

	userIDChanged := state != nil && state.UserID != "" && userID != "" && state.UserID != userID
	if state == nil || forceNewVisit || userIDChanged || eventTime.Sub(state.LastActionTime) > b.store.visitTimeout {
		created, err := b.createNewVisit(ctx, siteID, visitorID, eventTime, isEvent, recordsAction)
		if err != nil {
			return nil, false, err
		}
		b.states[key] = created
		return created, true, nil
	}

	b.states[key] = state
	return state, false, nil
}

// GetExisting returns Worker-owned state only when the hit still belongs to an
// existing visit. Heartbeat pings use this path because PHP never creates a
// visit for an orphaned or expired ping.
func (b *VisitBatch) GetExisting(
	ctx context.Context,
	siteID int64,
	visitorID string,
	eventTime time.Time,
) (*VisitState, bool, error) {
	key := visitKey(siteID, visitorID, eventTime)
	state, found := b.states[key]
	if !found {
		if _, loaded := b.stateLoaded[key]; loaded {
			state = b.stateCandidates[key]
		} else {
			var err error
			state, err = b.store.Get(ctx, siteID, visitorID, eventTime)
			if errors.Is(err, redis.Nil) {
				state = nil
			} else if err != nil {
				return nil, false, fmt.Errorf("load existing visit candidate: %w", err)
			}
			b.stateCandidates[key] = state
			b.stateLoaded[key] = struct{}{}
		}
		if state == nil {
			return nil, false, nil
		}
	}
	if eventTime.Sub(state.LastActionTime) > b.store.visitTimeout {
		return nil, false, nil
	}
	b.states[key] = state
	return state, true, nil
}

func (b *VisitBatch) createNewVisit(
	ctx context.Context,
	siteID int64,
	visitorID string,
	eventTime time.Time,
	isEvent bool,
	recordsAction bool,
) (*VisitState, error) {
	idVisit, err := idgen.NextVisitID()
	if err != nil {
		return nil, fmt.Errorf("generate visit ID: %w", err)
	}

	var previous *VisitorProfile
	profileIdentity := visitorProfileIdentity{siteID: siteID, visitorID: visitorID}
	if b.store.visitorProfileStore != nil {
		if staged, ok := b.profiles[profileIdentity]; ok {
			previous = cloneVisitorProfile(staged)
		} else if _, loaded := b.profileLoaded[profileIdentity]; loaded {
			previous = cloneVisitorProfile(b.profileCandidates[profileIdentity])
		} else {
			previous, err = b.store.visitorProfileStore.Get(ctx, siteID, visitorID)
			if err != nil {
				return nil, fmt.Errorf("load visitor profile candidate: %w", err)
			}
			b.profileCandidates[profileIdentity] = previous
			b.profileLoaded[profileIdentity] = struct{}{}
		}
	}

	visitCount := 1
	visitorReturning := 0
	var firstVisitTime, previousVisitTime, lastOrderTime *time.Time
	if previous != nil {
		visitCount = previous.TotalVisits + 1
		if visitCount > 1 {
			visitorReturning = 1
		}
		if !previous.FirstVisitTime.IsZero() {
			first := previous.FirstVisitTime
			firstVisitTime = &first
		}
		if visitCount > 1 && !previous.LastVisitTime.IsZero() {
			last := previous.LastVisitTime
			previousVisitTime = &last
		}
		if previous.LastOrderTime != nil {
			lastOrder := *previous.LastOrderTime
			lastOrderTime = &lastOrder
		}
	}

	if b.store.visitorProfileStore != nil {
		finalProfile := cloneVisitorProfile(previous)
		if finalProfile == nil {
			finalProfile = &VisitorProfile{SiteID: siteID, VisitorID: visitorID}
		}
		if finalProfile.FirstVisitTime.IsZero() {
			finalProfile.FirstVisitTime = eventTime
		}
		finalProfile.LastVisitTime = eventTime
		finalProfile.TotalVisits = visitCount
		b.profiles[profileIdentity] = finalProfile
	}

	totalEvents := 0
	if recordsAction && isEvent {
		totalEvents = 1
	}
	totalActions := 0
	totalInteractions := 0
	if recordsAction {
		totalActions = 1
		totalInteractions = 1
	}
	return &VisitState{
		IDVisit:            idVisit,
		SiteID:             siteID,
		VisitorID:          visitorID,
		FirstActionTime:    eventTime,
		LastActionTime:     eventTime,
		TotalActions:       totalActions,
		TotalEvents:        totalEvents,
		PageviewPosition:   0,
		VisitorReturning:   visitorReturning,
		VisitorCountVisits: visitCount,
		TotalInteractions:  totalInteractions,
		EcommerceCartKnown: true,
		FirstVisitTime:     firstVisitTime,
		PreviousVisitTime:  previousVisitTime,
		LastOrderTime:      lastOrderTime,
	}, nil
}

func cloneVisitorProfile(profile *VisitorProfile) *VisitorProfile {
	if profile == nil {
		return nil
	}
	clone := *profile
	if profile.LastOrderTime != nil {
		lastOrder := *profile.LastOrderTime
		clone.LastOrderTime = &lastOrder
	}
	return &clone
}

// RecordOrder stages the absolute last-order state for both the active visit
// and the cross-visit visitor profile. Nothing becomes visible until the batch
// publication transaction runs after all required storage writes succeed.
func (b *VisitBatch) RecordOrder(ctx context.Context, state *VisitState, orderTime time.Time) error {
	if b == nil || state == nil || orderTime.IsZero() {
		return fmt.Errorf("invalid staged ecommerce order state")
	}
	lastOrder := orderTime
	state.LastOrderTime = &lastOrder
	if b.store == nil || b.store.visitorProfileStore == nil {
		return nil
	}

	profileIdentity := visitorProfileIdentity{siteID: state.SiteID, visitorID: state.VisitorID}
	profile := cloneVisitorProfile(b.profiles[profileIdentity])
	if profile == nil {
		if _, loaded := b.profileLoaded[profileIdentity]; loaded {
			profile = cloneVisitorProfile(b.profileCandidates[profileIdentity])
		} else {
			var err error
			profile, err = b.store.visitorProfileStore.Get(ctx, state.SiteID, state.VisitorID)
			if err != nil {
				return fmt.Errorf("load visitor profile for ecommerce order: %w", err)
			}
			b.profileCandidates[profileIdentity] = profile
			b.profileLoaded[profileIdentity] = struct{}{}
		}
	}
	if profile == nil {
		profile = &VisitorProfile{SiteID: state.SiteID, VisitorID: state.VisitorID}
	}
	if profile.FirstVisitTime.IsZero() {
		profile.FirstVisitTime = state.FirstActionTime
		if state.FirstVisitTime != nil && !state.FirstVisitTime.IsZero() {
			profile.FirstVisitTime = *state.FirstVisitTime
		}
	}
	if profile.LastVisitTime.IsZero() {
		profile.LastVisitTime = state.FirstActionTime
	}
	if profile.TotalVisits <= 0 {
		profile.TotalVisits = state.VisitorCountVisits
		if profile.TotalVisits <= 0 {
			profile.TotalVisits = 1
		}
	}
	profile.LastOrderTime = &lastOrder
	b.profiles[profileIdentity] = profile
	return nil
}

// States returns the final state for each Redis visit key in this batch.
func (b *VisitBatch) States() []*VisitState {
	states := make([]*VisitState, 0, len(b.states))
	for _, state := range b.states {
		states = append(states, state)
	}
	return states
}

// Publish atomically exposes absolute visit and visitor-profile state. The
// commands are idempotent, so an uncertain Redis response can be replayed.
func (b *VisitBatch) Publish(ctx context.Context) error {
	publication, err := b.StatePublication()
	if err != nil {
		return err
	}
	if err := publication.Validate(); err != nil {
		return fmt.Errorf("validate visit batch publication: %w", err)
	}
	_, err = b.store.redis.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
		publication.Queue(ctx, pipe)
		return nil
	})
	if err != nil {
		return fmt.Errorf("publish visit batch: %w", err)
	}
	return nil
}
