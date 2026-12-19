package agents_test

import (
	"fmt"
	"testing"

	"organizer/internal/accounts"
	"organizer/internal/agents"
	"organizer/internal/apitest"
)

// answering is the runner's work of answering for the agents turned on there: agent → its item.
func answering(t *testing.T, c *apitest.Client, ids ...int64) map[int64]map[string]any {
	t.Helper()
	q := ""
	for i, id := range ids {
		if i > 0 {
			q += ","
		}
		q += fmt.Sprint(id)
	}
	st, v := c.JSON("GET", "/api/agents/runner/work?runner=lab-pc&agents="+q, nil)
	if st != 200 {
		t.Fatalf("work: %d %v", st, v)
	}
	out := map[int64]map[string]any{}
	for _, x := range v.([]any) {
		m := x.(map[string]any)
		if m["reason"] == "messages" {
			if _, ok := m["task_id"]; ok {
				t.Errorf("an item of answering with a task: %v", m)
			}
			out[int64(m["agent_id"].(float64))] = m
		}
	}
	return out
}

// claimAndEnd claims the agent's run of answering and ends it with outcome (after fn, what the agent does meanwhile).
func claimAndEnd(t *testing.T, c *apitest.Client, agentID int64, outcome string, fn func(run map[string]any)) map[string]any {
	t.Helper()
	st, run := c.Obj("POST", "/api/agents/runner/claim", map[string]any{"agent_id": agentID, "reason": "messages", "runner": "lab-pc"})
	if st != 200 || run["reason"] != "messages" || run["task_id"] != nil || run["since"] == "" || run["until"] == "" {
		t.Fatalf("claim: %d %v", st, run)
	}
	if fn != nil {
		fn(run)
	}
	expect(t, "end "+outcome, status(t, c, "POST", "/api/agents/runner/end", map[string]any{"run_id": run["run_id"], "status": outcome, "summary": "answered"}), 204)
	return run
}

func say(t *testing.T, c *apitest.Client, channel any, text string) {
	t.Helper()
	expect(t, "say "+text, status(t, c, "POST", "/api/chat", map[string]any{"channel": channel, "text": text}), 200)
}

// An agent is started for what is addressed to it, only from whom it talks with, once per item.
func TestAgentAnswersByItself(t *testing.T) {
	w := newWorld(t)
	botID, bot := w.agent(t, w.fede, "fedebot", nil)
	if len(answering(t, w.fede, botID)) != 0 {
		t.Fatal("work for a new agent")
	}

	// Its owner writes to it: work for it (only for a runner that has it on), with the cursors its inbox reads.
	_, dm := w.fede.Obj("POST", "/api/chat/direct", map[string]any{"user_id": botID})
	say(t, w.fede, dm["id"], "how many motors are left?")
	work := answering(t, w.fede, botID)
	if it := work[botID]; it == nil || it["pending"] != 1.0 || it["agent"] != "fedebot" || it["since"] == "" {
		t.Fatalf("work after the owner's message: %v", work)
	}
	if len(answering(t, w.fede, botID+100)) != 0 {
		t.Error("work for an agent not turned on there")
	}
	_, all := w.fede.JSON("GET", "/api/agents/runner/work", nil)
	if len(all.([]any)) != 0 {
		t.Errorf("work for a runner that names no agents (an older app): %v", all)
	}
	// marco's runner: nothing of fede's agent, and no claim.
	if len(answering(t, w.marco, botID)) != 0 {
		t.Error("marco's runner sees fede's agent")
	}
	expect(t, "marco claims", status(t, w.marco, "POST", "/api/agents/runner/claim", map[string]any{"agent_id": botID, "reason": "messages"}), 404)

	// Claimed: no second run while it runs; its own answer starts nothing; ended ok, the message is handled.
	run := claimAndEnd(t, w.fede, botID, "ok", func(run map[string]any) {
		expect(t, "second claim", status(t, w.fede, "POST", "/api/agents/runner/claim", map[string]any{"agent_id": botID, "reason": "messages"}), 409)
		if len(answering(t, w.fede, botID)) != 0 {
			t.Error("work while it runs")
		}
		expect(t, "step", status(t, w.fede, "POST", "/api/agents/runner/steps", map[string]any{"run_id": run["run_id"], "kind": "say", "text": "reading the inbox"}), 204)
		say(t, bot, dm["id"], "12 motors")
	})
	if len(answering(t, w.fede, botID)) != 0 {
		t.Error("work again after the run")
	}
	expect(t, "nothing to claim", status(t, w.fede, "POST", "/api/agents/runner/claim", map[string]any{"agent_id": botID, "reason": "messages"}), 409)

	// The run, without a task, with its steps: in the agent's runs; the board and the sync go on.
	_, runs := w.fede.JSON("GET", fmt.Sprintf("/api/agents/%d/runs", botID), nil)
	r0 := runs.([]any)[0].(map[string]any)
	if r0["id"] != run["run_id"] || r0["task_id"] != nil || r0["reason"] != "messages" || r0["status"] != "ok" || len(r0["steps"].([]any)) != 1 {
		t.Errorf("the agent's runs: %v", runs)
	}
	expect(t, "marco reads the runs", status(t, w.marco, "GET", fmt.Sprintf("/api/agents/%d/runs", botID), nil), 403)
	expect(t, "sync", status(t, w.fede, "GET", "/api/sync", nil), 200)
	_, task := w.fede.Obj("POST", "/api/agent-tasks", map[string]any{"title": "count the motors", "agent_id": botID})
	expect(t, "a task", status(t, w.fede, "GET", fmt.Sprintf("/api/agent-tasks/%v", task["id"]), nil), 200)

	// marco, without a link: his mention in #general reaches nothing, starts nothing.
	_, sync := w.fede.Obj("GET", "/api/sync", nil)
	general := apitest.Path(sync, "chatChannels", 0, "id")
	say(t, w.marco, general, "+fedebot are you there?")
	if len(answering(t, w.fede, botID)) != 0 {
		t.Error("marco without a link starts the agent")
	}

	// A todo its owner assigns to it, and his update on it.
	_, e := w.fede.Obj("POST", "/api/entries", map[string]any{"text": "check the PSU ++fedebot"})
	work = answering(t, w.fede, botID)
	if it := work[botID]; it == nil || it["pending"] != 1.0 {
		t.Fatalf("work after an assignment: %v", work)
	}
	claimAndEnd(t, w.fede, botID, "ok", nil)
	expect(t, "an update", status(t, w.fede, "POST", fmt.Sprintf("/api/entries/%v/log", e["id"]), map[string]any{"text": "the 24V one first"}), 204)
	if it := answering(t, w.fede, botID)[botID]; it == nil || it["pending"] != 1.0 {
		t.Fatalf("work after an update: %v", it)
	}
	// Ended by the agent itself (task_run_end): handled all the same; the runner's end is then 409.
	st, r := w.fede.Obj("POST", "/api/agents/runner/claim", map[string]any{"agent_id": botID, "reason": "messages"})
	if st != 200 {
		t.Fatalf("claim: %d %v", st, r)
	}
	agents.EndRun(ws(t), asAgent(botID, w.fedeID), r["run_id"], "ok", "done")
	expect(t, "the runner's end", status(t, w.fede, "POST", "/api/agents/runner/end", map[string]any{"run_id": r["run_id"], "status": "ok"}), 409)
	if len(answering(t, w.fede, botID)) != 0 {
		t.Error("work after the agent ended its run")
	}

	// marco with a link: his private chat starts it; then his mention in #general once the agent is in it.
	_, link := w.fede.Obj("POST", "/api/agent-links", map[string]any{"agent_id": botID, "peer_kind": "person", "peer_id": w.marcoID})
	expect(t, "marco consents", status(t, w.marco, "POST", fmt.Sprintf("/api/agent-links/%v/consent", link["id"]), nil), 204)
	_, mdm := w.marco.Obj("POST", "/api/chat/direct", map[string]any{"user_id": botID})
	say(t, w.marco, mdm["id"], "the drawings?")
	if it := answering(t, w.fede, botID)[botID]; it == nil || it["pending"] != 1.0 {
		t.Fatalf("work after a linked person's message: %v", it)
	}
	claimAndEnd(t, w.fede, botID, "ok", nil)
	expect(t, "link with #general", status(t, w.fede, "POST", "/api/agent-links", map[string]any{"agent_id": botID, "peer_kind": "channel", "peer_id": general}), 200)
	say(t, w.marco, general, "a message for everybody")
	if len(answering(t, w.fede, botID)) != 0 {
		t.Error("a channel's message that does not name it")
	}
	say(t, w.marco, general, "+fedebot the drawings please")
	if it := answering(t, w.fede, botID)[botID]; it == nil || it["pending"] != 1.0 {
		t.Fatalf("work after a mention in a channel: %v", it)
	}

	// Paused: nothing; resumed: there again.
	w.fede.JSON("PATCH", fmt.Sprintf("/api/agents/%d", botID), map[string]any{"paused": true})
	if len(answering(t, w.fede, botID)) != 0 {
		t.Error("work of a paused agent")
	}
	w.fede.JSON("PATCH", fmt.Sprintf("/api/agents/%d", botID), map[string]any{"paused": false})

	// Errors: tried again, MAX_ERRORS times in a row; then given up and its owner told.
	for i := 1; i <= agents.MAX_ERRORS; i++ {
		if answering(t, w.fede, botID)[botID] == nil {
			t.Fatalf("no work after %d errors", i-1)
		}
		claimAndEnd(t, w.fede, botID, "error", nil)
	}
	if len(answering(t, w.fede, botID)) != 0 {
		t.Error("work after giving up")
	}
	if accounts.Acc.Get("SELECT COUNT(*) AS n FROM notifications WHERE user_id = ? AND actor_id = ? AND title LIKE '%could not answer%'", w.fedeID, botID).Int("n") != 1 {
		t.Error("the owner was not told")
	}

	// Over its requests per hour: it waits.
	say(t, w.fede, dm["id"], "and the screws?")
	w.fede.JSON("PATCH", fmt.Sprintf("/api/agents/%d", botID), map[string]any{"policy": map[string]any{"maxPerHour": 1}})
	if len(answering(t, w.fede, botID)) != 0 {
		t.Error("work over the requests per hour")
	}
	w.fede.JSON("PATCH", fmt.Sprintf("/api/agents/%d", botID), map[string]any{"policy": map[string]any{"maxPerHour": 300}})
	if answering(t, w.fede, botID)[botID] == nil {
		t.Error("no work back under the requests per hour")
	}
}

// Two agents answering each other stop after BOT_TURNS answers in a row in a conversation, until a person writes.
func TestAgentsDoNotTalkForever(t *testing.T) {
	w := newWorld(t)
	botID, bot := w.agent(t, w.fede, "fedebot", nil)
	helperID, helper := w.agent(t, w.fede, "fedehelper", nil)
	_, sync := w.fede.Obj("GET", "/api/sync", nil)
	general := apitest.Path(sync, "chatChannels", 0, "id")
	for _, id := range []int64{botID, helperID} {
		expect(t, "link with #general", status(t, w.fede, "POST", "/api/agent-links", map[string]any{"agent_id": id, "peer_kind": "channel", "peer_id": general}), 200)
	}
	for i := 0; i < agents.BOT_TURNS; i++ {
		say(t, helper, general, fmt.Sprintf("+fedebot step %d?", i))
		if answering(t, w.fede, botID)[botID] == nil {
			t.Fatalf("no work at the agent's message %d", i)
		}
		claimAndEnd(t, w.fede, botID, "ok", func(map[string]any) { say(t, bot, general, fmt.Sprintf("+fedehelper step %d done", i)) })
	}
	say(t, helper, general, "+fedebot and the next one?")
	work := answering(t, w.fede, botID)
	if work[botID] != nil {
		t.Fatalf("work after %d answers in a row to agents: %v", agents.BOT_TURNS, work)
	}
	// A person writes there: the agent starts again, the held message with it.
	say(t, w.fede, general, "+fedebot go on")
	if it := answering(t, w.fede, botID)[botID]; it == nil || it["pending"] != 2.0 {
		t.Fatalf("work after a person's message: %v", it)
	}
	claimAndEnd(t, w.fede, botID, "ok", func(map[string]any) { say(t, bot, general, "+fedehelper going on") })
	say(t, helper, general, "+fedebot thanks")
	if answering(t, w.fede, botID)[botID] == nil {
		t.Error("no work after the count started again")
	}
	// A private chat between them has no person in it: three answers, then it waits there.
	_, dm := helper.Obj("POST", "/api/chat/direct", map[string]any{"user_id": botID})
	claimAndEnd(t, w.fede, botID, "ok", nil)
	for i := 0; i < agents.BOT_TURNS; i++ {
		say(t, bot, dm["id"], "ok")
	}
	say(t, helper, dm["id"], "one more?")
	if answering(t, w.fede, botID)[botID] != nil {
		t.Error("work in a private chat of agents after three answers")
	}
}
