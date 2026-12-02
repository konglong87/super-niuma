// Command super-team-demo fills an empty Super state directory with a fixed,
// believable bot team for README screenshots: four bots, tasks in every state a
// person looks at, memories awaiting review, a skill, a routine and one
// accepted handoff.
//
// It talks to the real services over the real SQLite store and starts nothing:
// no platform, no worker, no model. Tasks that are "running" or "in review"
// point at Runs that wait for approval, so the Desktop reconcile loop finds
// them in a legitimate pending state and leaves them as they are.
//
//	go run ./scripts/super-team-demo -state-dir "$(mktemp -d)"
//
// A directory the tool filled earlier can be filled again: it is emptied first.
// Any other non-empty directory, and the real default state directory, are
// refused.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/konglong87/super-niuma/internal/super"
	"github.com/konglong87/super-niuma/internal/super/artifact"
	"github.com/konglong87/super-niuma/internal/super/bot"
	"github.com/konglong87/super-niuma/internal/super/botmemory"
	"github.com/konglong87/super-niuma/internal/super/control"
	"github.com/konglong87/super-niuma/internal/super/execution"
	"github.com/konglong87/super-niuma/internal/super/handoff"
	"github.com/konglong87/super-niuma/internal/super/platform"
	"github.com/konglong87/super-niuma/internal/super/prompt"
	"github.com/konglong87/super-niuma/internal/super/sqlitestore"
	"github.com/konglong87/super-niuma/internal/super/task"
	"github.com/konglong87/super-niuma/internal/super/taskflow"
	"github.com/konglong87/super-niuma/internal/super/verification"
)

const (
	markerName    = ".super-team-demo"
	workspaceName = "demo-workspace"
	workerProfile = "worker"
	reviewProfile = "reviewer"
	// grantExpiresMS is 2100-01-01 UTC: the demo grants never lapse.
	grantExpiresMS = 4102444800000
)

func main() {
	stateDir := flag.String("state-dir", "", "empty, absolute directory to fill (never the real Super state)")
	flag.Parse()
	if err := generate(context.Background(), *stateDir); err != nil {
		fmt.Fprintln(os.Stderr, "super-team-demo:", err)
		os.Exit(1)
	}
	fmt.Println("demo state written to", filepath.Clean(*stateDir))
}

// generate fills stateDir. Everything it writes is a function of the code
// alone, apart from the clock the records are stamped from.
func generate(ctx context.Context, stateDir string) error {
	dir, err := prepareDir(stateDir)
	if err != nil {
		return err
	}
	// Nothing below may fall back to the user's real state, whatever a library does.
	if err := os.Setenv(super.StateDirectoryEnv, dir); err != nil {
		return err
	}
	workspace := filepath.Join(dir, workspaceName)
	if err := os.Mkdir(workspace, 0o700); err != nil {
		return err
	}
	if err := writeConfig(dir, workspace); err != nil {
		return err
	}
	store, err := sqlitestore.Open(ctx, filepath.Join(dir, super.DatabaseName))
	if err != nil {
		return err
	}
	defer store.Close()
	d, err := newDemo(store, dir, workspace)
	if err != nil {
		return err
	}
	return d.fill(ctx)
}

// prepareDir checks the target and returns its absolute path with the marker
// in place. An earlier demo directory is emptied; anything else non-empty is
// refused.
func prepareDir(stateDir string) (string, error) {
	if !filepath.IsAbs(stateDir) {
		return "", errors.New("-state-dir must be an absolute path")
	}
	dir, err := filepath.EvalSymlinks(filepath.Clean(stateDir))
	if err != nil {
		return "", fmt.Errorf("state directory: %w", err)
	}
	if home, err := os.UserHomeDir(); err == nil {
		real := filepath.Join(home, super.StateDirectoryName)
		if resolved, rerr := filepath.EvalSymlinks(real); rerr == nil {
			real = resolved
		}
		if dir == real {
			return "", errors.New("refusing to write into the real Super state directory")
		}
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return "", errors.New("state directory is not a directory")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	if len(entries) > 0 {
		if _, err := os.Lstat(filepath.Join(dir, markerName)); err != nil {
			return "", errors.New("state directory is not empty and was not made by this tool")
		}
		for _, e := range entries {
			if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
				return "", err
			}
		}
	}
	// The store insists on exactly this mode for its directory.
	if err := os.Chmod(dir, 0o700); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(dir, markerName), []byte("super-team-demo\n"), 0o600); err != nil {
		return "", err
	}
	return dir, nil
}

// demoGrant is what the demo profiles may do. Nothing is auto-approved, so a
// Run made from it only ever waits for a person.
func demoGrant(workspace, profile string) control.Grant {
	return control.Grant{ProfileID: profile, Revision: "demo", Workspace: workspace, Provider: "demo-offline", Model: "demo-model",
		MaxTokens: 10000, TimeoutMS: 10000, ExpiresAtMS: grantExpiresMS,
		Nodes:        []control.Node{{ID: "work", Instruction: "完成任务并写出结果文件", WritePaths: []string{"result.txt"}, MaxTurns: 2, MaxOutputTokens: 256}},
		Verification: verification.Policy{Version: "v1", Rules: []verification.Rule{{Path: "result.txt", Kind: verification.KindTextContains, Expected: "完成"}}},
		Targets:      []control.Target{{ID: "desktop", Provider: control.ProviderDesktop}}}
}

// writeConfig writes platform.json: two profiles over the demo workspace and
// the team section (keyword rules and a time zone, no classifier model).
func writeConfig(dir, workspace string) error {
	cfg := platform.Config{Version: platform.ConfigVersion, Workers: 1,
		Team: &platform.TeamConfig{
			Timezone:      "Asia/Shanghai",
			DefaultHandle: "writer",
			Rules: []platform.TeamRule{
				{Handle: "coder", Keywords: []string{"报错", "bug", "修复", "代码", "构建", "依赖"}},
				{Handle: "researcher", Keywords: []string{"调研", "竞品", "对比", "分析"}},
				{Handle: "writer", Keywords: []string{"客户反馈", "文档", "周报", "文案"}},
			},
		},
		Profiles: []platform.Profile{
			{ID: workerProfile, Name: "演示执行者", Enabled: true, Scopes: []string{control.LocalScope}, Grant: demoGrant(workspace, workerProfile)},
			{ID: reviewProfile, Name: "演示审查者", Enabled: true, Scopes: []string{control.LocalScope}, Grant: demoGrant(workspace, reviewProfile)},
		}}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, platform.ConfigFileName), append(data, '\n'), 0o600)
}

// clock hands out strictly increasing times, so a task's history reads in order
// and the page can sort by recency.
type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }
func (c *clock) advance(d time.Duration) {
	c.t = c.t.Add(d)
}

type demo struct {
	p         control.Principal
	dir       string
	workspace string
	store     *sqlitestore.Store
	clk       *clock

	bots      *bot.Service
	tasks     *task.Service
	prompts   *prompt.Service
	memory    *botmemory.Service
	handoffs  *handoff.Service
	artifacts *artifact.Service
	engine    *control.Engine
}

func newDemo(store *sqlitestore.Store, dir, workspace string) (*demo, error) {
	// Two days back, to the second: the records read as a team that has worked a while.
	clk := &clock{t: time.Now().UTC().Add(-48 * time.Hour).Truncate(time.Second)}
	d := &demo{p: control.Principal{Scope: control.LocalScope, Owner: control.LocalOwner, LocalAdmin: true},
		dir: dir, workspace: workspace, store: store, clk: clk}
	d.bots = bot.NewService(store, clk.now)
	d.tasks = task.NewService(store, clk.now)
	// Routines count their slots from creation, so they use the real clock:
	// the first slot lies ahead of the launch, never behind it.
	d.prompts = prompt.NewService(store, time.Now)
	d.memory = botmemory.NewService(store, clk.now)
	d.handoffs = handoff.NewService(store, workers{d}, store, clk.now)
	arts, err := artifact.NewService(store, filepath.Join(dir, "artifacts"))
	if err != nil {
		return nil, err
	}
	d.artifacts = arts
	d.engine = &control.Engine{Store: store, Executor: noExecutor{}, Authority: allowAll{}, Verifier: control.FileVerifier{},
		Sender: noSender{}, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Now: clk.now}
	return d, nil
}

// noExecutor, allowAll and noSender satisfy the engine without ever running
// anything: the demo starts no worker, so no Run is executed.
type noExecutor struct{}

func (noExecutor) Execute(context.Context, execution.Request) (execution.Result, error) {
	return execution.Result{}, errors.New("the demo runs no model")
}

type allowAll struct{}

func (allowAll) Current(context.Context, control.Principal, control.Grant) error { return nil }

type noSender struct{}

func (noSender) Send(context.Context, control.Target, string, string) (control.Receipt, error) {
	return control.Receipt{}, errors.New("the demo delivers nothing")
}

// workers answers the handoff rules from the bot roster.
type workers struct{ d *demo }

func (w workers) EnabledWorker(ctx context.Context, _, handle string) (bool, error) {
	b, err := w.d.bots.Get(ctx, w.d.p, handle)
	if errors.Is(err, control.ErrNotFound) {
		return false, nil
	}
	return err == nil && b.Enabled && b.Role == bot.RoleWorker, err
}

type botSpec struct {
	handle, name, duty string
	role               bot.Role
}

var botSpecs = []botSpec{
	{"writer", "写作牛马", "负责写周报、说明文档、对外文案和客户沟通稿，擅长把零散材料整理成条理清楚的文字。", bot.RoleWorker},
	{"coder", "编码牛马", "负责修复缺陷、改代码、补测试和处理构建问题，改动要小，并说明验证方式。", bot.RoleWorker},
	{"researcher", "调研牛马", "负责竞品调研、资料对比和数据分析，结论要有出处，并区分事实和判断。", bot.RoleWorker},
	{"reviewer", "审查牛马", "独立检查其他牛马交付的结果：是否满足需求、有没有遗漏和风险，给出通过或打回意见。", bot.RoleReviewer},
}

var allWorkers = []string{"coder", "researcher", "writer"}

// taskSpec is one task and where its story stops.
type taskSpec struct {
	id, title, text string
	assignee        string
	basis           task.Basis
	reason          string
	end             task.State // Done, InReview, Running, Blocked, Waiting or Recorded (clarify)
	note            string     // the reason the last transition records
	file            *fileSpec
}

type fileSpec struct{ name, text string }

var taskSpecs = []taskSpec{
	{id: "demo-feedback-weekly", title: "整理本周客户反馈",
		text:     "整理本周客户反馈：把工单和群里收集到的反馈按“功能建议、使用问题、价格疑问”三类归档，每类写出出现次数和两三条有代表性的原话，最后给一页纸的周报。",
		assignee: "writer", basis: task.BasisRule, reason: "请求里出现“客户反馈”，命中写作牛马的关键词规则", end: task.Done,
		note: "审查通过：三类归档完整，数量与原始记录一致，原话未被改写",
		file: &fileSpec{"feedback-weekly.md", "# 本周客户反馈\n\n- 功能建议：12 条\n- 使用问题：9 条\n- 价格疑问：4 条\n"}},
	{id: "demo-export-garbled", title: "修复导出报表中文乱码",
		text:     "修复导出报表中文乱码：导出的 CSV 在 Excel 里打开，中文列变成问号。请定位原因、修复，并补一条覆盖中文列名的测试。",
		assignee: "coder", basis: task.BasisRule, reason: "请求里出现“修复”，命中编码牛马的关键词规则", end: task.Done,
		note: "审查通过：已补 UTF-8 BOM 并新增中文列名测试，原有测试全部通过",
		file: &fileSpec{"export-fix.md", "# 修复说明\n\n导出文件缺少 UTF-8 BOM，Excel 按本地编码解析。已在写出前补上，并增加测试。\n"}},
	{id: "demo-competitor-research", title: "调研竞品的登录方式",
		text:     "调研竞品的登录方式：对比三款同类产品是否支持扫码登录、第三方登录和免密登录，列出对比表，并说明哪些做法值得我们参考。",
		assignee: "researcher", basis: task.BasisRule, reason: "请求里出现“调研”和“对比”，命中调研牛马的关键词规则", end: task.Done,
		note: "审查通过：对比表覆盖三款产品，结论注明了信息来源",
		file: &fileSpec{"login-compare.md", "# 登录方式对比\n\n| 产品 | 扫码 | 第三方 | 免密 |\n| --- | --- | --- | --- |\n| 产品甲 | 支持 | 支持 | 不支持 |\n| 产品乙 | 支持 | 不支持 | 支持 |\n| 产品丙 | 不支持 | 支持 | 不支持 |\n"}},
	{id: "demo-dependency-upgrade", title: "升级前端依赖并跑通构建",
		text:     "升级前端依赖并跑通构建：把前端依赖升到最新补丁版本，保证构建和单元测试都能通过，不要引入新的警告。",
		assignee: "coder", basis: task.BasisRule, reason: "请求里出现“依赖”和“构建”，命中编码牛马的关键词规则", end: task.Blocked,
		note: "run failed: 安装依赖时多次超时，已换用备用源仍未成功，需要人工确认网络环境"},
	{id: "demo-report-period", title: "做一份销售数据报表",
		text: "做一份销售数据报表，下周一要用。", end: task.Waiting,
		note: "等待补充信息：需要确认统计周期（按周还是按月）和要不要按地区拆分"},
	{id: "demo-pricing-research", title: "调研同类产品的定价方案",
		text:     "调研同类产品的定价方案：整理三款产品的套餐、价格和限制，对比我们现有的定价，指出差距最大的两项。",
		assignee: "researcher", basis: task.BasisRule, reason: "请求里出现“调研”和“对比”，命中调研牛马的关键词规则", end: task.InReview,
		file: &fileSpec{"pricing-compare.md", "# 定价对比（初稿）\n\n三款产品均提供免费版和两档付费版，差距最大的是团队版的席位数和导出限制。\n"}},
	{id: "demo-login-error", title: "修复登录页报错",
		text:     "修复登录页报错：用户输入正确密码后偶尔提示“网络异常”，刷新后又正常。请定位原因、给出修复，并补一条回归测试。",
		assignee: "coder", basis: task.BasisRule, reason: "请求里出现“报错”和“修复”，命中编码牛马的关键词规则", end: task.Running},
	{id: "demo-clarify-vague", title: "把上次说的那个整理一下",
		text: "把上次说的那个整理一下", end: task.Recorded},
}

func (d *demo) assignment(s taskSpec) task.Assignment {
	return task.Assignment{Assignee: s.assignee, Candidates: allWorkers, Excluded: []string{}, Basis: s.basis, Reason: s.reason}
}

// run starts a Run that waits for approval and returns its id.
func (d *demo) run(ctx context.Context, key, objective string, profile string) (string, error) {
	grant := demoGrant(d.workspace, profile)
	// A local-scope Run that comes from no work order must name the source
	// binding it answers to. The demo configures no channel, so this one points
	// nowhere: the platform can never approve or execute these Runs.
	grant.SourceBindingID, grant.SourceBindingHash = "demo-binding", control.Digest("demo-binding")
	r, _, err := d.engine.StartWith(ctx, d.p, control.StartInput{Key: key, Objective: objective, Grant: grant, Ingress: ingress(d.p.Scope, key, objective)})
	if err != nil {
		return "", fmt.Errorf("start run %s: %w", key, err)
	}
	return r.ID, nil
}

// ingress identifies a task-driven Run in the engine's replay table, the way
// the task flow does.
func ingress(scope, key, objective string) *control.Ingress {
	id := sha256.Sum256([]byte(scope + "\x00" + key))
	content := sha256.Sum256([]byte(key + "\x00" + objective))
	name := hex.EncodeToString(id[:])
	return &control.Ingress{Account: taskflow.IngressAccount, EventID: name, MessageID: name, ContentHash: hex.EncodeToString(content[:])}
}

func (d *demo) registerFile(ctx context.Context, taskID, producer string, f fileSpec) error {
	root := filepath.Join(d.workspace, taskID)
	if err := os.MkdirAll(root, 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(root, f.name), []byte(f.text), 0o600); err != nil {
		return err
	}
	sum := sha256.Sum256([]byte(f.text))
	_, err := d.artifacts.Register(ctx, artifact.RegisterInput{Scope: d.p.Scope, TaskID: taskID, Attempt: 1, Producer: producer, WorkRoot: root,
		Receipt: execution.WriteReceipt{Path: f.name, SHA256: hex.EncodeToString(sum[:]), Bytes: int64(len(f.text)), AttemptID: "demo-" + taskID}})
	if err != nil {
		return fmt.Errorf("register artifact of %s: %w", taskID, err)
	}
	return nil
}

// buildTask walks one task through the transitions the platform would make,
// stopping where its spec says. Time moves a little between every step.
func (d *demo) buildTask(ctx context.Context, s taskSpec) (task.Task, error) {
	step := func() { d.clk.advance(4 * time.Minute) }
	step()
	input := taskflow.Input{TaskID: s.id, Text: s.text, Clarify: s.end == task.Recorded}
	if _, err := d.store.InsertInput(ctx, d.p.Scope, input); err != nil {
		return task.Task{}, fmt.Errorf("input of %s: %w", s.id, err)
	}
	t, err := d.tasks.Create(ctx, d.p, task.CreateInput{ID: s.id, Title: s.title})
	if err != nil {
		return t, fmt.Errorf("create %s: %w", s.id, err)
	}
	switch s.end {
	case task.Recorded:
		return t, nil
	case task.Waiting:
		step()
		return d.tasks.Wait(ctx, d.p, s.id, t.Version, s.note)
	}
	step()
	if t, err = d.tasks.Route(ctx, d.p, s.id, t.Version, d.assignment(s)); err != nil {
		return t, err
	}
	step()
	if t, err = d.tasks.Start(ctx, d.p, s.id, t.Version, "worker run started"); err != nil {
		return t, err
	}
	if s.end == task.Running {
		runID, err := d.run(ctx, "task."+s.id+".1.worker", "Task: "+s.text, workerProfile)
		if err != nil {
			return t, err
		}
		_, err = d.store.InsertLink(ctx, d.p.Scope, taskflow.Link{TaskID: s.id, Attempt: t.Attempt, Kind: taskflow.KindWorker, RunID: runID, CreatedAt: d.clk.now()})
		return t, err
	}
	if s.end == task.Blocked {
		step()
		return d.tasks.Block(ctx, d.p, s.id, t.Version, s.note)
	}
	if s.file != nil {
		if err = d.registerFile(ctx, s.id, s.assignee, *s.file); err != nil {
			return t, err
		}
	}
	step()
	if t, err = d.tasks.SubmitForReview(ctx, d.p, s.id, t.Version, "worker run delivered"); err != nil {
		return t, err
	}
	step()
	if t, err = d.tasks.BeginReview(ctx, d.p, s.id, t.Version, "review started"); err != nil {
		return t, err
	}
	if s.end == task.InReview {
		runID, err := d.run(ctx, "task."+s.id+".1.review", "Review the result of task "+s.id, reviewProfile)
		if err != nil {
			return t, err
		}
		_, err = d.store.InsertLink(ctx, d.p.Scope, taskflow.Link{TaskID: s.id, Attempt: t.Attempt, Kind: taskflow.KindReview, RunID: runID, CreatedAt: d.clk.now()})
		return t, err
	}
	step()
	return d.tasks.Complete(ctx, d.p, s.id, t.Version, s.note)
}

func (d *demo) fill(ctx context.Context) error {
	for _, b := range botSpecs {
		d.clk.advance(time.Minute)
		profile := workerProfile
		if b.role == bot.RoleReviewer {
			profile = reviewProfile
		}
		if _, err := d.bots.Create(ctx, d.p, bot.CreateInput{Handle: b.handle, DisplayName: b.name, Responsibility: b.duty, ProfileID: profile, Role: b.role}); err != nil {
			return fmt.Errorf("bot %s: %w", b.handle, err)
		}
	}
	for _, s := range taskSpecs {
		if _, err := d.buildTask(ctx, s); err != nil {
			return fmt.Errorf("task %s: %w", s.id, err)
		}
	}
	if err := d.handoff(ctx); err != nil {
		return err
	}
	return d.knowledge(ctx)
}

// handoff records the researcher passing its finished comparison to the writer,
// and the child task that follows from it, which the writer is now working on.
func (d *demo) handoff(ctx context.Context) error {
	const parent = "demo-competitor-research"
	d.clk.advance(3 * time.Minute)
	text := "把登录方式对比的结论整理成一页对内说明，重点写哪些做法值得我们参考。"
	h, err := d.handoffs.Propose(ctx, d.p, handoff.Proposal{ParentTask: parent, From: "researcher", To: "writer", Text: text, Refs: []string{}, Seq: 1})
	if err != nil {
		return fmt.Errorf("handoff: %w", err)
	}
	if h.State != handoff.StateAccepted {
		return fmt.Errorf("handoff was %s: %s", h.State, h.Reason)
	}
	_, err = d.buildTask(ctx, taskSpec{id: h.ChildTask, title: "整理登录方式对比说明", text: text, assignee: "writer",
		basis: task.BasisExplicit, reason: "调研牛马交接给写作牛马", end: task.Running})
	return err
}

// knowledge adds the memories, the skill and the routine.
func (d *demo) knowledge(ctx context.Context) error {
	d.clk.advance(2 * time.Minute)
	for _, in := range []botmemory.ProposeInput{
		{Layer: botmemory.LayerBot, Key: "writer", Text: "周报里引用客户原话时保持原文，不要改写，并注明来自哪个渠道。", TaskID: "demo-feedback-weekly"},
		{Layer: botmemory.LayerBot, Key: "coder", Text: "修复缺陷时先写一条能复现问题的测试，再改代码，最后说明怎么验证的。", TaskID: "demo-export-garbled"},
	} {
		d.clk.advance(time.Minute)
		if _, _, err := d.memory.Propose(ctx, d.p, in); err != nil {
			return fmt.Errorf("memory candidate: %w", err)
		}
	}
	d.clk.advance(time.Minute)
	if _, _, err := d.memory.Add(ctx, d.p, botmemory.AddInput{Layer: botmemory.LayerGlobal, Text: "回复一律使用简体中文，先给结论，再给依据。", Active: true}); err != nil {
		return fmt.Errorf("active memory: %w", err)
	}
	if _, err := d.prompts.Create(ctx, d.p, prompt.CreateInput{Name: "weekly-summary", Kind: prompt.KindSkill,
		Body: "按“本周完成、进行中、风险与阻塞”三段整理，每段不超过五条，语气平实，不夸大。"}); err != nil {
		return fmt.Errorf("skill: %w", err)
	}
	if _, err := d.prompts.Create(ctx, d.p, prompt.CreateInput{Name: "monthly-feedback", Kind: prompt.KindRoutine, BotHandle: "writer",
		Body: "汇总上个月的客户反馈，按类别给出数量和有代表性的原话。", Schedule: "0 9 1 * *"}); err != nil {
		return fmt.Errorf("routine: %w", err)
	}
	return nil
}
