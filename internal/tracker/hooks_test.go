package tracker

import (
	"context"
	"errors"
	"testing"
)

func TestHookManager_Register(t *testing.T) {
	m := NewHookManager()

	// Register a hook
	called := false
	m.Register(HookBeforeParse, func(ctx context.Context, data *HookData) error {
		called = true
		return nil
	})

	if m.Count(HookBeforeParse) != 1 {
		t.Errorf("expected 1 hook, got %d", m.Count(HookBeforeParse))
	}

	// Execute and verify
	err := m.Execute(context.Background(), HookBeforeParse, &HookData{})
	if err != nil {
		t.Errorf("unexpected error: %v", err)
	}
	if !called {
		t.Error("hook was not called")
	}
}

func TestHookManager_Execute_MultipleHooks(t *testing.T) {
	m := NewHookManager()

	order := []int{}
	m.Register(HookAfterParse, func(ctx context.Context, data *HookData) error {
		order = append(order, 1)
		return nil
	})
	m.Register(HookAfterParse, func(ctx context.Context, data *HookData) error {
		order = append(order, 2)
		return nil
	})
	m.Register(HookAfterParse, func(ctx context.Context, data *HookData) error {
		order = append(order, 3)
		return nil
	})

	err := m.Execute(context.Background(), HookAfterParse, &HookData{})
	if err != nil {
		t.Errorf("unexpected error: %v", err)
	}

	if len(order) != 3 {
		t.Errorf("expected 3 hooks called, got %d", len(order))
	}
	for i, v := range order {
		if v != i+1 {
			t.Errorf("hooks not called in order: expected %d at position %d, got %d", i+1, i, v)
		}
	}
}

func TestHookManager_Execute_BeforeHook_AbortOnError(t *testing.T) {
	m := NewHookManager()
	expectedErr := errors.New("abort")

	called := false
	m.Register(HookBeforeParse, func(ctx context.Context, data *HookData) error {
		return expectedErr
	})
	m.Register(HookBeforeParse, func(ctx context.Context, data *HookData) error {
		called = true
		return nil
	})

	err := m.Execute(context.Background(), HookBeforeParse, &HookData{})
	if err != expectedErr {
		t.Errorf("expected error %v, got %v", expectedErr, err)
	}
	if called {
		t.Error("second hook should not have been called")
	}
}

func TestHookManager_Execute_AfterHook_ContinueOnError(t *testing.T) {
	m := NewHookManager()

	called := false
	m.Register(HookAfterParse, func(ctx context.Context, data *HookData) error {
		return errors.New("error")
	})
	m.Register(HookAfterParse, func(ctx context.Context, data *HookData) error {
		called = true
		return nil
	})

	err := m.Execute(context.Background(), HookAfterParse, &HookData{})
	if err != nil {
		t.Errorf("after hooks should not return error: %v", err)
	}
	if !called {
		t.Error("second hook should have been called")
	}
}

func TestHookManager_Clear(t *testing.T) {
	m := NewHookManager()

	m.Register(HookBeforeParse, func(ctx context.Context, data *HookData) error {
		return nil
	})
	m.Register(HookAfterParse, func(ctx context.Context, data *HookData) error {
		return nil
	})

	if m.Count(HookBeforeParse) != 1 {
		t.Errorf("expected 1 before hook, got %d", m.Count(HookBeforeParse))
	}

	m.Clear(HookBeforeParse)

	if m.Count(HookBeforeParse) != 0 {
		t.Errorf("expected 0 before hooks after clear, got %d", m.Count(HookBeforeParse))
	}
	if m.Count(HookAfterParse) != 1 {
		t.Errorf("expected 1 after hook (not cleared), got %d", m.Count(HookAfterParse))
	}
}

func TestHookManager_ClearAll(t *testing.T) {
	m := NewHookManager()

	m.Register(HookBeforeParse, func(ctx context.Context, data *HookData) error {
		return nil
	})
	m.Register(HookAfterParse, func(ctx context.Context, data *HookData) error {
		return nil
	})

	m.ClearAll()

	if m.Count(HookBeforeParse) != 0 {
		t.Errorf("expected 0 before hooks after clear all, got %d", m.Count(HookBeforeParse))
	}
	if m.Count(HookAfterParse) != 0 {
		t.Errorf("expected 0 after hooks after clear all, got %d", m.Count(HookAfterParse))
	}
}

func TestHookManager_Execute_NoHooks(t *testing.T) {
	m := NewHookManager()

	err := m.Execute(context.Background(), HookBeforeParse, &HookData{})
	if err != nil {
		t.Errorf("executing with no hooks should not error: %v", err)
	}
}

func TestHookData(t *testing.T) {
	data := &HookData{
		RequestMeta:   &RequestMeta{Method: "POST"},
		ParsedRequest: &ParsedRequest{SiteID: 1},
		Error:         errors.New("test"),
		Reason:        "excluded",
		SiteID:        1,
		VisitorID:     "abc123",
	}

	if data.RequestMeta.Method != "POST" {
		t.Error("RequestMeta not set correctly")
	}
	if data.ParsedRequest.SiteID != 1 {
		t.Error("ParsedRequest not set correctly")
	}
	if data.Error.Error() != "test" {
		t.Error("Error not set correctly")
	}
	if data.Reason != "excluded" {
		t.Error("Reason not set correctly")
	}
}
