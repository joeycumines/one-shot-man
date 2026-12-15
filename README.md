# one-shot-man (`osm`)

[![CI](https://github.com/joeycumines/one-shot-man/actions/workflows/ci.yml/badge.svg)](https://github.com/joeycumines/one-shot-man/actions/workflows/ci.yml)
[![Go Version](https://img.shields.io/github/go-mod/go-version/joeycumines/one-shot-man)](https://github.com/joeycumines/one-shot-man/blob/main/go.mod)
[![License](https://img.shields.io/github/license/joeycumines/one-shot-man)](LICENSE)

Refine reproducible one-shot prompts from your terminal, then paste them into the LLM UI you already use.

<p align="center">
  <img src="https://vhs.charm.sh/vhs-231LLSBeReAzfRuYvDcWhh.gif" alt="quickstart.gif" width="700">
</p>

`osm` is an extensible scriptable local-first CLI (with optional TUI) for constructing single-shot prompts:
files + diffs + notes + templates → prompt → clipboard.

It does **not** call any model API. No keys, no "[agent platform](docs/todo.md)", no network required.

I use this tool almost every day (work + personal projects).
Manually assembling and especially tweaking context was tiresome, so I built `osm` to help.

## Demos

<details>
<summary><strong>📋 Super-Document Builder (Visual TUI)</strong></summary>

Build structured prompts interactively with the visual TUI. Navigate with keyboard or mouse, add documents, and copy the final prompt to clipboard.

![super-document-visual.gif](https://vhs.charm.sh/vhs-7FBO5VD1uWeeW3hN3xFWdd.gif)

</details>

<details>
<summary><strong>💻 Super-Document Builder (Shell Mode)</strong></summary>

Prefer a REPL? Use `--shell` for a command-line interface to the same document builder.

![super-document-shell.gif](https://vhs.charm.sh/vhs-66rfa16MOgVKY2Mu7Yoyxn.gif)

</details>

<details>
<summary><strong>🔄 Mode Interoperability</strong></summary>

Switch seamlessly between visual TUI and shell modes. Documents persist across mode switches.

![super-document-interop.gif](https://vhs.charm.sh/vhs-TQnbpQp3N1tC6hKXQCYyC.gif)

</details>

<details>
<summary><strong>🔍 Code Review Workflow</strong></summary>

Assemble review context: files, git diffs, and focus notes. Generate a comprehensive review prompt.

![code-review.gif](https://vhs.charm.sh/vhs-mcoAMgE9oEdDMwdzDdYuZ.gif)

</details>

<details>
<summary><strong>🎯 Prompt Flow (Two-Step Builder)</strong></summary>

Let the model help write your prompt. Define a goal → generate meta-prompt → refine with task → assemble final.

![prompt-flow.gif](https://vhs.charm.sh/vhs-2OgtCV13DDgTkOy2WPrWui.gif)

</details>

<details>
<summary><strong>📝 Goal-Based Workflows</strong></summary>

Curated prompt templates for common tasks. Extensible with custom goals discovered from your filesystem.

![goal.gif](https://vhs.charm.sh/vhs-68PSt8wdj7OCCsXmMoY7hL.gif)

</details>

<details>
<summary><strong>☀️ Light Theme Variant</strong></summary>

![super-document-visual-light.gif](https://vhs.charm.sh/vhs-2FvzjqCUEbKdcIsqyFZ4vt.gif)

</details>

<details>
<summary><strong>🎮 Behavior Tree Shooter (Scripting Demo)</strong></summary>

A 2D top-down shooter running entirely in the terminal. Uses `osm:bt` (wrapping [go-behaviortree](https://github.com/joeycumines/go-behaviortree)) for enemy AI. Each type (grunt, sniper, pursuer, tank) has distinct behavior tree logic. Written in JavaScript, runs via `osm script` [scripts/example-04-bt-shooter.js](scripts/example-04-bt-shooter.js).

![script-example-bt-shooter.gif](https://vhs.charm.sh/vhs-lVtFOSWPuuc5J2TDG9yb3.gif)

</details>

<details>
<summary><strong>🤖 PA-BT Pick-and-Place (Scripting Demo)</strong></summary>

An autonomous agent solving a pick-and-place puzzle. Uses `osm:pabt` (wrapping [go-pabt](https://github.com/joeycumines/go-pabt)) to generate plans on-the-fly. The agent uses backchaining to achieve its goal. No user input; just watch it resolve blocking items and complete the task. Written in JavaScript, runs via `osm script` [scripts/example-05-pick-and-place.js](scripts/example-05-pick-and-place.js).

![script-example-pick-and-place.gif](https://vhs.charm.sh/vhs-CVwQJ064lUrQ6dWwoNj76.gif)

</details>

> **Note:** GIFs are auto-generated and reproducible. To regenerate: `make generate-tapes-and-gifs` (requires [VHS](https://github.com/charmbracelet/vhs)).

## Features

How it works:

```mermaid
%%{init: {'theme': 'base', 'themeVariables': { 'fontFamily': 'Arial', 'fontSize': '14px', 'primaryColor': '#fff', 'edgeLabelBackground':'#fff'}}}%%
flowchart LR
    classDef userNode fill: #e3f2fd, stroke: #1565c0, stroke-width: 2px, color: #0d47a1, rx: 10, ry: 10;
    classDef osmNode fill: #f3e5f5, stroke: #7b1fa2, stroke-width: 2px, color: #4a148c, rx: 10, ry: 10;
    classDef llmNode fill: #e8f5e9, stroke: #2e7d32, stroke-width: 2px, color: #1b5e20, rx: 10, ry: 10;
    classDef subGraphStyle fill: #ffffff, stroke: #cfd8dc, stroke-width: 2px, rx: 10, ry: 10, stroke-dasharray: 5 5;
    subgraph You ["User Context"]
        direction TB
        edit["Edit code in repo"]:::userNode
        run["Run osm"]:::userNode
    end
    subgraph OSM ["OSM Tool"]
        direction TB
        gather["Gather context<br/>(files/diffs/notes)"]:::osmNode
        render["Render prompt<br/>(templates/goals)"]:::osmNode
        clip["Copy to clipboard"]:::osmNode
    end
    subgraph LLM ["LLM Interface"]
        direction TB
        paste["Paste prompt"]:::llmNode
        answer["Get output"]:::llmNode
    end
    class You subGraphStyle
    class OSM subGraphStyle
    class LLM subGraphStyle
    edit --> run
    run --> gather
    gather --> render
    render --> clip
    clip -.-o paste
    paste --> answer
    linkStyle default stroke: #546e7a, stroke-width: 2px, fill: none;
```

### The "Daily Drivers"

These are the builtin commands to generate prompts from your codebase.

- **`osm code-review`**: Interactive code review prompt builder. Assembles files, git diffs, and notes into a structured review request.
- **`osm prompt-flow`**: Two-step prompt builder. Use this when you want the model to help shape the final ask (Meta-Prompt → Final Prompt).
- **`osm goal` (e.g. `commit-message`)**: Curated prompt templates and workflows (built-ins + discovery of custom goals).

### Consensus & Assembly

**`osm super-document`**: **Visual & Shell Modes**

**Summary:** Assembles a single, internally consistent document from multiple sources.

**The Workflow:** Use the TUI as a "bin" to collect inputs—such as multiple AI responses from an `osm code-review` session or various text files. The tool merges these documents with your repository context (files/diffs) and renders a final prompt designed to force internal consistency and discard hallucinations.

**Modes:**

- **Visual TUI:** Paste/Add documents, review content, and copy the result.
- **Shell REPL (`--shell`):** More functionality, just not quite as convenient.

**Why use it:** To improve quality and reliability. By aggregating multiple AI outputs and forcing them through a consistency template, you produce a higher-fidelity result than any single shot could achieve.

### PR Splitting

**`osm pr-split`**: **Interactive & Automated Modes**

**Summary:** Splits a large feature branch into a sequence of small, reviewable PRs.

**The Workflow:** Point it at a branch and a base. The tool analyzes the diff, groups files by directory/extension/dependency, generates a split plan, and can execute the plan — creating branches, cherry-picking changes, running verification, and optionally invoking the configured agent to resolve conflicts.

**Modes:**

- **Interactive TUI (`-interactive=true`, default):** Full-screen wizard with config, plan review, execution monitoring, verification panes, and agent conversation support. Navigate with keyboard or mouse.
- **Automated (`-interactive=false`):** Headless pipeline that analyzes, plans, executes, and verifies without user interaction. Suitable for CI or scripted workflows.

**Strategies:** `directory` (group by top-level directory), `directory-deep` (group by full directory path), `extension` (group by file type), `chunks` (fixed-size file chunks), `dependency` (Go import graph), `auto` (AI-assisted classification via the configured agent).

**Key flags:** `-base` (target branch), `-strategy`, `-max` (max files per PR), `-agent-command` (path to agent CLI), `-verify` (run verification after each split), `-resume` (continue from a saved plan).

See [docs/architecture.md](docs/architecture.md) for how `osm` is put together internally, and the chunk manifest [`internal/command/pr_split_manifest.json`](internal/command/pr_split_manifest.json) for the PR-split pipeline's load order and exports.

### Session Persistence

State persists locally to your terminal session.

- **Persistence:** You can start a workflow (e.g., `osm code-review`), exit it, and resume later.
- **Shared Context:** State is shared across compatible commands. You can gather context in one command and refine it in another.
- **Mode Interoperability:** *Distinct from session persistence*, this feature allows you to switch between Visual TUI and Shell REPL modes *within the same process* (see Demos above) without losing transient state.

### For Hackers / Scripting

Command `osm` is a scripting engine.

- **Powered by Goja:** An embedded JavaScript runtime powers the core workflows.
- **Native Bindings:** Includes native bindings for **Go Prompt** (Shell TUI), **Bubble Tea** (Arbitrary TUI), **Lipgloss** (styling), and the system clipboard.
- **Native Modules:** `osm:fetch` (browser-compatible Fetch API with AbortController), `osm:grpc` (Promise-based gRPC), `osm:exec` (child processes), `osm:os` (filesystem), `osm:bt` (behavior trees), `osm:pabt` (planning acting).
- **Customizable:** You can write your own interactive workflows in JavaScript that run natively in `osm`. The built-in commands (`code-review`, `goal`, etc) are actually scripts that you can inspect and modify.

**Philosophy:** Go code exposes reusable primitives (accessible via `osm script`), while all application-specific logic lives in JavaScript. Exposing the building blocks to build your own, custom implementations.

### Commands

| Command | Description |
|---|---|
| `help` | List available commands and usage |
| `version` | Print the osm version |
| `update` | Install the latest release over the running binary |
| `config` | Show or edit configuration |
| `init` | Initialize a new osm project |
| `script` | Run a JavaScript file or expression |
| `session` | Manage sessions (list, clean, purge, delete, info, path, id) |
| `prompt-flow` | Two-step prompt builder (meta-prompt → final prompt) |
| `code-review` | Interactive code review prompt builder |
| `super-document` | Assemble a single document from multiple sources (TUI + shell) |
| `completion` | Generate shell completions (bash, zsh, fish, powershell) |
| `goal` | Run curated prompt templates and workflows |
| `sync` | Notebook save/list and git-backed sync |
| `log` | View and manage session logs |
| `pr-split` | Split large PRs into reviewable chunks |
| `mcp-bridge` | Internal MCP bridge for agent-tool communication |

See [docs/reference/command.md](docs/reference/command.md) for full details.

Future functionality based on merits.
Fair warning: This may include features* which expand the scope of functionality.
See also [docs/todo.md](docs/todo.md).

(\*) Probably more along the lines of [Behavior Tree support](https://github.com/joeycumines/one-shot-man/pull/27) ([+ PA-BT](docs/reference/planning-and-acting-using-behavior-trees.md)) than [Tailwind SQL](https://tailwindsql.xyz/) though I make no promises 😛.

## Quickstart

Install a release binary: download the archive for your platform from [GitHub Releases](https://github.com/joeycumines/one-shot-man/releases), verify it against its `.sha256` file, and put `osm` (`osm.exe` on Windows) on your `PATH`. For example, on Linux amd64:

```sh
tag=vX.Y.Z  # the release to install
asset="osm-${tag}-linux-amd64.tar.gz"
curl -fsSLO "https://github.com/joeycumines/one-shot-man/releases/download/${tag}/${asset}"
curl -fsSLO "https://github.com/joeycumines/one-shot-man/releases/download/${tag}/${asset}.sha256"
echo "$(cat "${asset}.sha256")  ${asset}" | sha256sum -c -
tar -xzf "${asset}" osm
```

Archives are named `osm-<tag>-<goos>-<goarch>` and use `.tar.gz` for Linux and macOS (`amd64`, `arm64`; Linux also has `386`) and `.zip` for Windows (`386`, `amd64`, `arm64`). Once installed, `osm update` replaces the binary with the latest release.

Build from source: `go install …@latest` does not work, because `go.mod` has a `replace` directive. Clone the repository and run `go build -o osm ./cmd/osm` instead.

Sanity check:

```sh
osm version
osm help
osm goal -l
osm session id
```

Run a tiny non-interactive script:

```sh
osm script -e 'output.print("hello from osm")'
# hello from osm
```

See what "context" means (this is what the interactive flows build on):

```sh
osm script -e 'context.addPath("go.mod"); output.print(JSON.stringify(context.getStats()))'
# {"totalPaths":1,"files":1,"directories":0,"totalSize":...}
```

Then try an interactive workflow:

```sh
osm code-review
```

Inside the TUI, the loop is typically:
`add` (files) → `diff` (git) → `note` (freeform) → `show`/`copy`.

## Workflows worth trying

```sh
osm code-review
```

Build a single prompt for "review this change", with concrete focus areas.
Tip: `note --goals` prints pre-written review-focus snippets you can add quickly.

```sh
osm prompt-flow
```

Use this when you want a model to *help you write the final prompt*.
The flow is explicit: define goal + context → generate meta prompt → paste a task prompt → assemble final.

```sh
osm goal -l
osm goal <goal-name>
```

Goals are interactive "recipes" (implemented declaratively) for common software-engineering tasks.
They are extensible, and discovered automatically from your filesystem.

## Good defaults (and sharp edges)

- Works best when leveraging powerful chat-based models billed on a subscription basis.
- Clipboard-first is deliberate: it works in locked-down environments and stays provider-agnostic.

**Sharp edges / caveats:**

- **Script autodiscovery:** Discovery of user scripts works, but the file system traversal rules and UX are currently experimental.
- **Logging surface (`log.*`):** While available for debugging custom scripts, the logging API is not yet stable.

## Stability

N.B. The `osm` tool includes a scripting environment as a core component.

- Prompts and commands are subject to change, but are likely to remain largely stable.
- No stable (v1) release; APIs are pre-v1 and may change. This `README.md` is the single source of truth for stability.
- There are areas of active development:
    - JS bindings for the [Charm](https://github.com/charmbracelet) ecosystem (see also [docs/scripting.md](docs/scripting.md)).

## Docs

- [docs/README.md](docs/README.md)
- [docs/architecture.md](docs/architecture.md) — high-level architecture
- [docs/shell-completion.md](docs/shell-completion.md)
- [docs/reference/command.md](docs/reference/command.md)
- [docs/reference/goal.md](docs/reference/goal.md)
- [docs/configuration.md](docs/configuration.md) (deep: [docs/reference/config.md](docs/reference/config.md))
- [docs/session.md](docs/session.md)
- [docs/scripting.md](docs/scripting.md)
- [docs/security.md](docs/security.md)
- [CHANGELOG.md](CHANGELOG.md)

## Visuals

- [docs/visuals/architecture.md](docs/visuals/architecture.md)
- [docs/visuals/workflows.md](docs/visuals/workflows.md)

## Development

```sh
make help # note: gmake on macOS (brew install make)
```

Build, lint, and test everything:

```sh
make         # default: build + lint + test
make test    # tests only (add GO_TEST_FLAGS=-race for race detection)
make lint    # vet + staticcheck + deadcode
make cover   # coverage report
```

Cross-platform testing (requires targets from `example.config.mk`):

```sh
make make-all-in-container   # Linux (Docker)
make make-all-run-windows    # Windows (remote host)
```

## Contributing

Contributions welcome. Please ensure `make` passes with zero failures on all three platforms (macOS, Linux, Windows) before submitting a PR. See [AGENTS.md](AGENTS.md) for detailed development guidance.

## License

See [LICENSE](LICENSE).
