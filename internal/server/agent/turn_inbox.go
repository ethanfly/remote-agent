package agent

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/ethanfly/remote-agent/internal/server/auth"
	"github.com/ethanfly/remote-agent/internal/store"
)

const (
	// LiveInputQueue runs a message as its own turn after the current turn finishes.
	LiveInputQueue = "queue"
	// LiveInputSteer injects a message into the running turn before the next model call.
	LiveInputSteer = "steer"
	// MaxLivePendingInputs bounds queued + unconsumed steered messages per session.
	MaxLivePendingInputs = 20
)

var (
	ErrTurnNotRunning      = errors.New("turn is not accepting live inputs")
	ErrTooManyPendingInput = errors.New("待发送消息已达上限（20 条），请先等待执行或清理队列")
)

// PendingInput is a user message accepted while a web chain turn is running.
// It becomes a persisted chat message only once the engine actually consumes it
// (steer) or starts executing it as a follow-up turn (queue), keeping timeline order exact.
type PendingInput struct {
	ID            string             `json:"id"`
	SessionID     string             `json:"session_id"`
	Mode          string             `json:"mode"`   // steer | queue
	Status        string             `json:"status"` // pending | injecting | steering | queued
	Content       string             `json:"content"`
	ModelID       string             `json:"model_id,omitempty"`
	UserID        string             `json:"user_id"`
	Username      string             `json:"username,omitempty"`
	AttachmentIDs []string           `json:"attachment_ids,omitempty"`
	Attachments   []store.Attachment `json:"attachments,omitempty"`
	EnqueuedAt    int64              `json:"enqueued_at"`

	engine        string
	seq           uint64
	bridgeSent    bool
	bridgeSending bool
	persisted     bool
}

type sessionInbox struct {
	mu     sync.Mutex // serializes /steer POST batches to preserve arrival order on bridge
	items  []*PendingInput
	track  map[string]*PendingInput // steers ever sent/queued for bridge consumption reconciliation
	seqGen uint64
}

func (c *Coordinator) inboxForLocked(sessionID string) *sessionInbox {
	if c.inboxes == nil {
		c.inboxes = make(map[string]*sessionInbox)
	}
	box := c.inboxes[sessionID]
	if box == nil {
		box = &sessionInbox{track: make(map[string]*PendingInput)}
		c.inboxes[sessionID] = box
	}
	return box
}

func withContinuedPayload(payload any, continued bool) any {
	raw, err := json.Marshal(payload)
	if err != nil {
		return payload
	}
	m := map[string]any{}
	if json.Unmarshal(raw, &m) != nil || m == nil {
		return payload
	}
	if continued {
		m["continued"] = true
	} else {
		delete(m, "continued")
	}
	return m
}

func defaultLivePrompt(atts []store.Attachment) string {
	hasImg := false
	for _, a := range atts {
		if a.Kind == "image" {
			hasImg = true
			break
		}
	}
	if hasImg {
		return "请查看我上传的图片，并结合图片内容帮助我分析或处理任务。"
	}
	return "请查看并分析我上传的文件。"
}

func (c *Coordinator) pendingViewsLocked(sessionID string) []*PendingInput {
	views := []*PendingInput{}
	if box := c.inboxes[sessionID]; box != nil {
		for _, it := range box.items {
			cp := *it
			views = append(views, &cp)
		}
	}
	return views
}

func (c *Coordinator) publishPendingLocked(sessionID string) {
	if c.broker != nil {
		c.broker.PublishSession(sessionID, "pending_inputs", map[string]any{"items": c.pendingViewsLocked(sessionID)})
	}
}

// PendingInputs returns a snapshot of currently pending steers and queued messages.
func (c *Coordinator) PendingInputs(sessionID string) []*PendingInput {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.pendingViewsLocked(sessionID)
}

// EnqueueLiveInput registers a message while a web chain turn is running.
// Returns the effective mode ("steer" or "queue") or ErrTurnNotRunning if the
// current turn ended (or was stopped) before it could be enqueued.
func (c *Coordinator) EnqueueLiveInput(sessionID string, item *PendingInput, mode string, engine string) (string, error) {
	if item == nil {
		return "", errors.New("empty input")
	}
	if mode != LiveInputSteer && mode != LiveInputQueue {
		mode = LiveInputQueue
	}
	if item.Content == "" && len(item.Attachments) > 0 {
		item.Content = defaultLivePrompt(item.Attachments)
	}
	// Slash context commands and very large payloads are executed as standalone
	// follow-up turns rather than injected mid-context.
	if isCommand(item.Content) || len(item.Content) > 200*1024 {
		mode = LiveInputQueue
	}

	c.mu.Lock()
	t := c.turns[sessionID]
	if t == nil || !t.running || !t.chain || t.stopped {
		c.mu.Unlock()
		return "", ErrTurnNotRunning
	}
	box := c.inboxForLocked(sessionID)
	if len(box.items) >= MaxLivePendingInputs {
		c.mu.Unlock()
		return "", ErrTooManyPendingInput
	}
	if item.ID == "" {
		item.ID = auth.NewID("in")
	}
	box.seqGen++
	item.SessionID = sessionID
	item.Mode = mode
	item.engine = engine
	item.EnqueuedAt = time.Now().UnixMilli()
	item.seq = box.seqGen
	item.bridgeSent = false
	item.bridgeSending = false
	item.persisted = false
	if mode == LiveInputSteer {
		item.Status = "pending"
		box.track[item.ID] = item
	} else {
		item.Status = "queued"
	}
	box.items = append(box.items, item)
	c.publishPendingLocked(sessionID)
	c.mu.Unlock()

	if mode == LiveInputSteer && engine == EngineFreeHand {
		m := c.peekFreeHand()
		if m != nil && m.url() != "" {
			if at := m.activeTurn(sessionID); at != nil && at.runID != "" {
				runID := at.runID
				go c.deliverFreeHandSteers(sessionID, runID, []string{item.ID})
			}
		}
	}
	return mode, nil
}

func (c *Coordinator) hasAnyPendingItems(sessionID string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if box := c.inboxes[sessionID]; box != nil {
		return len(box.items) > 0
	}
	return false
}

func (c *Coordinator) hasSteerInputs(sessionID string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	box := c.inboxes[sessionID]
	if box == nil {
		return false
	}
	for _, it := range box.items {
		if it.Mode == LiveInputSteer {
			return true
		}
	}
	return false
}

// drainClassicSteers atomically removes classic steer messages from the pending
// list; caller then appends them to the model context and persists them in order.
func (c *Coordinator) drainClassicSteers(sessionID string) []*PendingInput {
	c.mu.Lock()
	defer c.mu.Unlock()
	box := c.inboxes[sessionID]
	if box == nil || len(box.items) == 0 {
		return nil
	}
	var drained []*PendingInput
	kept := box.items[:0]
	for _, it := range box.items {
		if it.Mode == LiveInputSteer {
			drained = append(drained, it)
		} else {
			kept = append(kept, it)
		}
	}
	box.items = kept
	if len(drained) > 0 {
		c.publishPendingLocked(sessionID)
	}
	return drained
}

// clearInboxItemsLocked removes visible pending items. Caller holds c.mu.
func (c *Coordinator) clearInboxItemsLocked(sessionID string) {
	box := c.inboxes[sessionID]
	if box == nil || len(box.items) == 0 {
		return
	}
	box.items = nil
	c.publishPendingLocked(sessionID)
}

func (c *Coordinator) abortChainInbox(sessionID string) {
	c.mu.Lock()
	box := c.inboxes[sessionID]
	if box != nil && len(box.items) > 0 {
		c.publishPendingLocked(sessionID)
	}
	delete(c.inboxes, sessionID)
	if t := c.turns[sessionID]; t != nil {
		t.chain = false
	}
	c.mu.Unlock()
}

func removeItemByID(items []*PendingInput, id string) ([]*PendingInput, bool) {
	for i, it := range items {
		if it.ID == id {
			return append(items[:i:i], items[i+1:]...), true
		}
	}
	return items, false
}

// RemovePendingInput cancels one pending item by ID. For steers already delivered
// to FreeHand bridge it withdraws from bridge inbox first; if the model has already
// taken the message it reports delivered=true and the upcoming steer_consumed event
// finalizes persistence and removal.
func (c *Coordinator) RemovePendingInput(sessionID, inputID string) (removed bool, delivered bool, err error) {
	c.mu.Lock()
	box := c.inboxes[sessionID]
	var item *PendingInput
	if box != nil {
		for _, it := range box.items {
			if it.ID == inputID {
				item = it
				break
			}
		}
	}
	if item == nil {
		c.mu.Unlock()
		return false, false, nil
	}
	// Items not yet handed to the bridge transport can never be consumed by the model;
	// remove them under c.mu so a queued sender's pre-POST check also skips them.
	if item.Mode == LiveInputQueue || item.engine != EngineFreeHand || (!item.bridgeSent && !item.bridgeSending) {
		items, _ := removeItemByID(box.items, inputID)
		box.items = items
		delete(box.track, inputID)
		c.publishPendingLocked(sessionID)
		c.mu.Unlock()
		return true, false, nil
	}
	c.mu.Unlock()

	m := c.peekFreeHand()
	var runID string
	if m != nil && m.url() != "" {
		if at := m.activeTurn(sessionID); at != nil {
			runID = at.runID
		}
	}
	if m != nil && runID != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		resp, callErr := m.steerOnBridge(ctx, map[string]any{
			"action": "remove", "session_id": sessionID, "run_id": runID, "steer_id": inputID,
		})
		cancel()
		if callErr == nil && resp != nil {
			if resp.Removed || resp.Inactive {
				c.mu.Lock()
				if b := c.inboxes[sessionID]; b != nil {
					b.items, _ = removeItemByID(b.items, inputID)
					c.publishPendingLocked(sessionID)
				}
				c.mu.Unlock()
				return true, false, nil
			}
			// removed == false on an active bridge turn means the model's take_pending
			// already removed it from _inbox; steer_consumed is guaranteed to follow.
			return false, true, nil
		}
		// Bridge unreachable: fall back to local removal; turn will end via disconnect watchdog
		// or finish normally, and leftover items are swept at chain end.
	}

	c.mu.Lock()
	removedAny := false
	if b := c.inboxes[sessionID]; b != nil {
		var ok bool
		b.items, ok = removeItemByID(b.items, inputID)
		removedAny = ok
		c.publishPendingLocked(sessionID)
	}
	c.mu.Unlock()
	return removedAny, false, nil
}

// ClearPendingInputs removes all pending queued messages and withdraws undelivered
// steers from bridge inbox. Returns how many visible pending items were cleared.
func (c *Coordinator) ClearPendingInputs(sessionID string) int {
	c.mu.Lock()
	box := c.inboxes[sessionID]
	if box == nil || len(box.items) == 0 {
		c.mu.Unlock()
		return 0
	}
	n := len(box.items)
	steerIDs := make([]string, 0, n)
	for _, it := range box.items {
		if it.Mode == LiveInputSteer {
			steerIDs = append(steerIDs, it.ID)
		}
	}
	box.items = nil
	c.publishPendingLocked(sessionID)
	c.mu.Unlock()

	if len(steerIDs) > 0 {
		m := c.peekFreeHand()
		if m != nil && m.url() != "" {
			if at := m.activeTurn(sessionID); at != nil {
				ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
				_, _ = m.steerOnBridge(ctx, map[string]any{
					"action": "clear", "session_id": sessionID, "run_id": at.runID, "steer_ids": steerIDs,
				})
				cancel()
			}
		}
	}
	return n
}

// consumeFreeHandSteers marks IDs reported by bridge take_pending as delivered and
// returns the ones not yet persisted so caller can write them to message history.
func (c *Coordinator) consumeFreeHandSteers(sessionID string, ids []string) []*PendingInput {
	if len(ids) == 0 {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	box := c.inboxes[sessionID]
	if box == nil {
		return nil
	}
	var out []*PendingInput
	for _, id := range ids {
		item := box.track[id]
		if item == nil {
			for _, it := range box.items {
				if it.ID == id {
					item = it
					break
				}
			}
		}
		if item == nil || item.persisted {
			continue
		}
		item.persisted = true
		delete(box.track, id)
		box.items, _ = removeItemByID(box.items, id)
		out = append(out, item)
	}
	c.publishPendingLocked(sessionID)
	return out
}

// handleFreeHandUnconsumedSteers reconciles steers still left in bridge _inbox when
// the FreeHand turn ended without consuming them.
func (c *Coordinator) handleFreeHandUnconsumedSteers(sessionID string, ids []string, stopped bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	box := c.inboxes[sessionID]
	if box == nil || len(ids) == 0 {
		return
	}
	want := make(map[string]bool, len(ids))
	for _, id := range ids {
		want[id] = true
	}
	changed := false
	kept := make([]*PendingInput, 0, len(box.items))
	for _, it := range box.items {
		if want[it.ID] && !it.persisted {
			changed = true
			if stopped {
				delete(box.track, it.ID)
				continue
			}
			it.Mode = LiveInputQueue
			it.Status = "queued"
			delete(box.track, it.ID)
		}
		kept = append(kept, it)
	}
	box.items = kept
	if changed {
		c.publishPendingLocked(sessionID)
	}
}

// flushPendingFreeHandSteers delivers steer messages that were waiting for bridge startup.
func (c *Coordinator) flushPendingFreeHandSteers(sessionID, runID string) {
	c.deliverFreeHandSteers(sessionID, runID, nil)
}

// deliverFreeHandSteers posts pending FreeHand steers to bridge /steer sequentially
// (preserving enqueue order). Exactly-once rules:
//   - bridge dedupes by steer_id and tombstones withdrawn IDs.
//   - explicit 409 means bridge never queued the item -> convert to queue follow-up.
//   - ambiguous transport errors leave item in pending; steer_consumed, done.unconsumed_steers
//     or end-of-turn sweep will reconcile it without loss or duplication.
func (c *Coordinator) deliverFreeHandSteers(sessionID, runID string, ids []string) {
	if sessionID == "" || runID == "" {
		return
	}
	m := c.peekFreeHand()
	if m == nil || m.url() == "" {
		return
	}

	c.mu.Lock()
	box := c.inboxes[sessionID]
	if box == nil {
		c.mu.Unlock()
		return
	}
	want := map[string]bool{}
	for _, id := range ids {
		want[id] = true
	}
	batch := []*PendingInput{}
	for _, it := range box.items {
		if it.Mode != LiveInputSteer || it.bridgeSent || it.bridgeSending {
			continue
		}
		if ids != nil && !want[it.ID] {
			continue
		}
		it.bridgeSending = true
		it.Status = "injecting"
		batch = append(batch, it)
	}
	if len(batch) == 0 {
		c.mu.Unlock()
		return
	}
	c.publishPendingLocked(sessionID)
	c.mu.Unlock()

	// Serialize concurrent batches for this session so bridge _inbox order is stable.
	box.mu.Lock()
	defer box.mu.Unlock()

	for _, it := range batch {
		// Skip if item was cancelled/converted while waiting on postMu.
		c.mu.Lock()
		b := c.inboxes[sessionID]
		stillSteer := false
		if b != nil {
			for _, cur := range b.items {
				if cur == it && cur.Mode == LiveInputSteer && !cur.bridgeSent {
					stillSteer = true
					break
				}
			}
		}
		c.mu.Unlock()
		if !stillSteer {
			continue
		}

		steerText := it.Content
		images := make([]map[string]string, 0)
		if len(it.Attachments) > 0 {
			var turnUser *store.User
			var turnDevice *store.Device
			var turnSession *store.ChatSession
			turnTarget := TargetDevice
			m.turnsMu.Lock()
			if at := m.turns[sessionID]; at != nil && at.runID == runID {
				turnUser, turnDevice, turnSession, turnTarget = at.user, at.device, at.session, at.execTarget
			}
			m.turnsMu.Unlock()
			if turnUser != nil && turnDevice != nil && turnSession != nil {
				// Deliver attachments to the same execution target (device or sandbox)
				// as this FreeHand turn before the model sees the steered message.
				pushCtx, pushCancel := context.WithTimeout(context.Background(), 90*time.Second)
				note, imgs := c.buildFreeHandAttachmentDelivery(pushCtx, m, turnUser, turnDevice, turnSession, turnTarget, it.Attachments, 12)
				pushCancel()
				steerText += note
				images = imgs
			}
		}
		payload := map[string]any{
			"action":     "enqueue",
			"session_id": sessionID,
			"run_id":     runID,
			"steer_id":   it.ID,
			"text":       steerText,
		}
		if len(images) > 0 {
			payload["images"] = images
		}

		reqCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		resp, err := m.steerOnBridge(reqCtx, payload)
		cancel()

		c.mu.Lock()
		b = c.inboxes[sessionID]
		if err == nil {
			if resp != nil && resp.Status == "cancelled" {
				// Withdrawn via tombstone on bridge: ensure not in visible items or tracking.
				if b != nil {
					b.items, _ = removeItemByID(b.items, it.ID)
					delete(b.track, it.ID)
					c.publishPendingLocked(sessionID)
				}
			} else {
				if it.persisted {
					c.mu.Unlock()
					continue
				}
				it.bridgeSending = false
				it.bridgeSent = true
				if it.Mode == LiveInputSteer {
					it.Status = "steering"
				}
				if b != nil {
					c.publishPendingLocked(sessionID)
				}
			}
			c.mu.Unlock()
			continue
		}

		var he *bridgeSteerHTTPError
		if errors.As(err, &he) && he.StatusCode == 409 {
			// Bridge definitively rejected before queueing: run as follow-up turn instead.
			it.bridgeSending = false
			if it.Mode == LiveInputSteer && !it.persisted {
				it.Mode = LiveInputQueue
				it.Status = "queued"
				if b != nil {
					delete(b.track, it.ID)
					c.publishPendingLocked(sessionID)
				}
			}
			c.mu.Unlock()
			continue
		}
		// Ambiguous failure: clear in-flight flag; reconciled by steer_consumed / end-of-turn sweep.
		it.bridgeSending = false
		if it.Mode == LiveInputSteer {
			it.Status = "pending"
		}
		c.mu.Unlock()
	}
}

// nextQueuedOrClose converts any remaining unconsumed steers to queued turns and pops
// the next queued item. When nothing remains it closes chain acceptance atomically
// under c.mu so no enqueue can slip in after the chain stops listening.
func (c *Coordinator) nextQueuedOrClose(sessionID string) *PendingInput {
	c.mu.Lock()
	defer c.mu.Unlock()
	box := c.inboxes[sessionID]
	if box != nil {
		for _, it := range box.items {
			if it.Mode == LiveInputSteer {
				it.Mode = LiveInputQueue
				it.Status = "queued"
				delete(box.track, it.ID)
			}
		}
		if len(box.items) > 0 {
			next := box.items[0]
			box.items = box.items[1:]
			c.publishPendingLocked(sessionID)
			return next
		}
	}
	if t := c.turns[sessionID]; t != nil {
		t.chain = false
	}
	delete(c.inboxes, sessionID)
	return nil
}

func (c *Coordinator) publishChainNotice(ctx context.Context, session *store.ChatSession, text string) {
	msg := &store.Message{
		ID:        auth.NewID("msg"),
		SessionID: session.ID,
		Role:      "assistant",
		Content:   "> " + text,
		CreatedAt: time.Now().UnixMilli(),
	}
	_ = c.store.AppendMessage(context.WithoutCancel(ctx), msg)
	c.broker.PublishSession(session.ID, "message", msg)
}

// RunWebTurnChain runs the first web turn and then executes queued follow-up
// messages sequentially while holding the session turn lock acquired by the caller.
// Caller must hold BeginTurn lock and call StartChainRun + defer finish().
func (c *Coordinator) RunWebTurnChain(ctx context.Context, user *store.User, device *store.Device, session *store.ChatSession, userPrompt, modelID string, attachments []store.Attachment, route Route) {
	curUser, curDevice, curSession := user, device, session
	curPrompt, curModel, curAtts := userPrompt, modelID, attachments
	curRoute := route
	var lastDoneCont bool
	curRoute.onDoneCont = func(cont bool) { lastDoneCont = cont }

	defer func() {
		if lastDoneCont && ctx.Err() == nil {
			// Advertised follow-ups in the previous agent_done but exited without
			// starting another turn: make sure listeners settle to idle.
			c.broker.PublishSession(session.ID, "agent_done", map[string]any{"ok": true})
		}
		c.mu.Lock()
		delete(c.inboxes, session.ID)
		c.mu.Unlock()
	}()

	for {
		c.runSingleTurn(ctx, curUser, curDevice, curSession, curPrompt, curModel, curAtts, curRoute)
		if ctx.Err() != nil {
			c.abortChainInbox(session.ID)
			return
		}
		next := c.nextQueuedOrClose(session.ID)
		if next == nil {
			return
		}

		if freshS, err := c.store.GetChatSession(ctx, session.ID); err == nil && freshS != nil {
			curSession = freshS
		}
		if freshD, err := c.store.GetDeviceByID(ctx, session.DeviceID); err == nil && freshD != nil {
			curDevice = freshD
		}
		curModel = next.ModelID
		if curSession.Project != nil {
			curModel = curSession.Project.Model
		}

		u, uErr := c.store.GetUserByID(ctx, next.UserID)
		if uErr != nil || u == nil {
			c.publishChainNotice(ctx, curSession, "已跳过一条排队消息：发送者账号不存在。")
			continue
		}
		if role, okRole := c.store.GetUserDeviceRole(ctx, u, curDevice); !okRole || !role.CanOperate() {
			c.publishChainNotice(ctx, curSession, "已跳过一条排队消息：发送者当前没有该设备的操作权限。")
			continue
		}
		if curSession.Project != nil && !curSession.Project.Valid(curDevice) {
			c.publishChainNotice(ctx, curSession, "已跳过一条排队消息：项目目录授权已失效。")
			continue
		}

		curUser = u
		curPrompt = next.Content
		curAtts = next.Attachments
		// Backup model authorization and resume state are strictly per single user turn.
		nextRoute := Route{onDoneCont: func(cont bool) { lastDoneCont = cont }}
		if curModel == "" && route.Primary != nil {
			nextRoute.Primary = route.Primary
		}
		curRoute = nextRoute
	}
}
