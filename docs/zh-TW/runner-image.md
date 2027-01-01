# 自訂 Runner 映像

[deploy/runner](../../deploy/runner/README.md)（英文）用發佈好的 `ghcr.io/j75689/cueflow:runner` 映像跑
[Runner](external-agents.md#在自己的機器上跑-agentrunner)。映像以 Debian 為底，內含：

- CueFlow；
- Node.js；
- Claude Code 與 Codex 的 ACP 橋接器；
- git、gh 和 SSH client。

agent 需要更多工具（其他 agent CLI、Python、ffmpeg⋯）時，就以它為底做自己的映像。不需要 clone 這個 repo。

## 映像與標籤

所有映像都在同一個套件 `ghcr.io/j75689/cueflow` 裡。`runner` 和 `agents` 提供 `linux/amd64` 與 `linux/arm64`，`slim` 只有 amd64。

| 映像 | 最新版本 | 指定版本 |
|---|---|---|
| `runner`：agents 加上 git、gh、SSH，以 `cueflow runner run` 啟動 | `runner` | `<版本>-runner`，例如 `1.0.0-runner` |
| `agents`：CueFlow 加上 Node.js 與 Claude Code／Codex 的 ACP 橋接器 | `agents` | `<版本>-agents` |
| `slim`：只有 CueFlow（distroless） | `latest` | `<版本>` |

映像只在[發佈版本](https://github.com/j75689/cueflow/releases)時 build，不是 `main` 上的每個 commit 都有；`latest`、`agents` 和 `runner` 也只在發佈新版本時移動。所以 `FROM ...:runner` 跟著最新版本走；想自己決定什麼時候升級，就釘 `<版本>-runner`。

## 只要一兩個套件

只需要幾個 Debian 套件的話，用 `RUNNER_EXTRA_PACKAGES` build 參數。這個做法需要原始碼：先把 `deploy/runner/docker-compose.yml` 裡的 `build:` 區塊取消註解，並把 `image:` 改成本機用的名稱，例如 `cueflow-runner:local`（不改的話，`docker compose pull` 會用發佈的映像蓋掉你 build 的版本），再執行：

```bash
RUNNER_EXTRA_PACKAGES="python3 ffmpeg" docker compose up -d --build
```

沒有 clone 的話，也可以直接從 repo build，再在 `.env` 設 `CUEFLOW_RUNNER_IMAGE=my-runner`：

```bash
docker build --target runner --build-arg RUNNER_EXTRA_PACKAGES="python3 ffmpeg" -t my-runner \
  https://github.com/j75689/cueflow.git#main
```

## 自己的 Dockerfile

把 Dockerfile 放在 `deploy/runner/docker-compose.yml` 旁邊。用 root 安裝，最後切回 `nonroot`：

```dockerfile
FROM ghcr.io/j75689/cueflow:runner
USER root
RUN apt-get update \
 && apt-get install -y --no-install-recommends python3 python3-venv ffmpeg \
 && rm -rf /var/lib/apt/lists/*
RUN npm install -g --omit=dev @google/gemini-cli@0.74.1 opencode-ai \
 && npm cache clean --force
USER nonroot:nonroot
```

接著讓 compose 改用它，有兩種做法：

- 把 `image:` 換成 `build: .`；
- 自己 build 並加上標籤，再在 `.env` 設定 `CUEFLOW_RUNNER_IMAGE`：

```bash
docker build -t my-runner . && echo CUEFLOW_RUNNER_IMAGE=my-runner >> .env
docker compose up -d
```

只存在你機器上的映像，`docker compose pull` 更新不到。要換上新版的底層映像，請用 `docker build --pull -t my-runner .` 重新 build，再執行一次 `docker compose up -d`。

agent 需要的東西要在 build 時裝好。執行時根檔案系統是唯讀的，家目錄是 tmpfs，所以 agent 在執行時用 `npm install -g` 或 `apt-get` 安裝都會失敗，寫在 `~` 下的東西重啟後也會消失。

除非你就是要改 Runner 的啟動方式，否則不要動 `ENTRYPOINT`、`CMD`、`WORKDIR` 和 `HEALTHCHECK`。

## 其他 ACP agent

每個 Runner 任務都會指定一個 *preset*，也就是 Runner pool connector 的 `preset` 欄位，可以是 `claude-code`、`codex`、`gemini`、`opencode`、`goose` 或 `custom`。Runner 會執行該 preset 的指令，所以映像裡要有那個 agent CLI，而且指令要找得到它：

| Preset | 預設指令 | 映像裡要做的事 |
|---|---|---|
| `claude-code`、`codex` | 映像內建的橋接器 | 不用做什麼 |
| `gemini` | `npx -y @google/gemini-cli@0.74.1 --acp`（每次重啟都要重新下載） | 安裝 `@google/gemini-cli@0.74.1`，並把指令對應到 `gemini --acp` |
| `opencode` | `opencode acp` | 安裝 `opencode-ai`；預設指令會在 `PATH` 上找到它 |
| `goose` | `goose acp` | 從 Goose 的 release 下載 `goose` 執行檔，放進 `/usr/local/bin` |
| `custom` | 無 | 對應一個指令（任何 ACP server 都可以） |

橋接器和 Gemini CLI 的版本固定在 `internal/connectors/acpagent/pins.txt`，preset 和映像都跟著它。

對應寫在 `config` volume 裡的 `runner.json`，跟 `register` 存下的憑證放在一起：

```json
{
  "commands": { "gemini": "gemini --acp", "custom": "/usr/local/bin/my-acp-server --stdio" },
  "auth_methods": { "custom": "oauth-personal" },
  "models": { "gemini": "gemini-2.5-pro" },
  "efforts": { "codex": "medium" },
  "allow_presets": ["claude-code", "gemini"]
}
```

- `commands`：取代 preset 的啟動指令。
- `auth_methods`：指定 ACP `authenticate` 的方法，給需要登入的 agent 用。
- `models`：釘住模型，優先於伺服器要求的模型。
- `efforts`：釘住思考強度（effort），透過 agent 的 `thought_level` 選項設定，優先於 agent 的 effort。
- `allow_presets`：拒絕其他 agent 的任務。
- `headers`：每個送往 CueFlow 的請求都會帶上，給放在 Cloudflare Access 後面的 CueFlow 用，見 [deploy/runner](../../deploy/runner/README.md#behind-cloudflare-access)（英文）。agent 拿不到這些 header。

映像裡沒有編輯器，檔案屬於 `nonroot`、權限 0600。可以用映像自帶的 Node.js 修改：

```bash
docker compose run --rm --entrypoint node runner -e '
  const fs = require("fs"), f = process.env.CUEFLOW_RUNNER_CONFIG, c = JSON.parse(fs.readFileSync(f));
  c.commands = { ...c.commands, gemini: "gemini --acp" };
  fs.writeFileSync(f, JSON.stringify(c, null, 2), { mode: 0o600 });'
docker compose up -d --force-recreate
```

憑證跟 Claude token 一樣放在 `.env`：

- Gemini CLI：`GEMINI_API_KEY`，需付費方案（[不再測試](external-agents.md#外部-agentacp)）。
- OpenCode：對應 provider 的金鑰，例如 `ANTHROPIC_API_KEY` 或 `OPENAI_API_KEY`。
- Goose：對應 provider 的金鑰，加上 `GOOSE_PROVIDER` 和 `GOOSE_MODEL`。

每個 agent 程序都會繼承容器的環境變數（`CUEFLOW_*` 除外），再加上 `runner.json` 裡的 `env` 和 `CUEFLOW_RUNNER_JOB`（見[任務留下的程序](#任務留下的程序)）。最後，在 pool 的 connector 設定對應的 `preset` 與標籤。

### 更改橋接器或 Gemini CLI 的版本

版本只記在 `internal/connectors/acpagent/pins.txt` 一個地方：每行一個 `<套件>@<版本>`，可以用 `#` 寫註解，換行必須是 LF（CRLF 會被拒絕）。`claude-code`、`codex`、`gemini` 這幾個 preset 會依它執行 `npx -y <spec>`，`agents` 和 `runner` 映像也依它安裝兩個橋接器。要升級某一個，改它那一行就好。

Gemini CLI 不在任何映像裡，只跟著 `gemini` preset 走。升級它時，本頁和[英文頁](../runner-image.md)提到版本的地方也要全部一起改；漏改的話，下面的 Go 測試會失敗。

推送前先檢查：

```bash
go test ./internal/connectors/acpagent/        # pins.txt、preset、Dockerfile 和文件是否一致
docker build --target agents -t cueflow:agents .
scripts/check-agent-pins.sh cueflow:agents     # 映像裡的橋接器印出的版本是否就是固定的版本
```

`scripts/check-agent-pins.sh [映像]` 預設檢查 `cueflow:agents`；要檢查 Runner 映像就傳入 `cueflow:runner`。CI 會跑這些 Go 測試，並對兩個映像各跑一次這個指令稿。

新版本也可能改變 agent 會向 CueFlow 詢問哪些動作。`TestRealAgentsAskCueFlow` 用真的橋接器配假的模型執行，不需要帳號，檢查 CueFlow 的工具能用，而 shell 和改檔案會被拒絕。`TestRealAgentsSendTheEffort` 檢查 agent 的 effort 會經由 Claude Code 和 Codex 送到模型；新版 Codex 若不再列出測試用的模型，就在 `internal/e2e/realagents_test.go` 換一個。CI 兩個都會跑，也可以自己跑：

```bash
npm install -g $(grep '^@agentclientprotocol/' internal/connectors/acpagent/pins.txt)
CUEFLOW_TEST_BACKEND=sqlite go test -count=1 -v -run TestRealAgents ./internal/e2e/
```

`PATH` 上找不到的 agent 會跳過。Google Antigravity 也在測試範圍內，版本寫在 `.github/workflows/ci.yml`。

**升級注意。** 映像現在內建 `claude-agent-acp` 0.120.1（原為 0.85.1）和 `codex-acp` 2.18.0（原為 2.1.1），`gemini` preset 使用 Gemini CLI 0.74.1（原為 0.62.0）。`agents` 階段的 `CLAUDE_ACP_VERSION` 和 `CODEX_ACP_VERSION` build 參數已移除，所以 `--build-arg CLAUDE_ACP_VERSION=...` 不會再有任何作用。想用其他版本 build，請改 `pins.txt`，再用那份原始碼 build。

## 憑證與工作目錄

沿用 [deploy/runner](../../deploy/runner/README.md#what-it-limits)（英文）的安排：映像只放工具，不放憑證；每次執行只拿到你交給它的東西。

| 路徑 | 掛載方式 | 原因 |
|---|---|---|
| `/config` | named volume，可讀寫 | `runner.json`：`register` 存下的 Runner token |
| `/work` | named volume，可讀寫 | agent clone 和修改的東西；`docker compose down -v` 會清掉 |
| `/etc/claude-code/managed-settings.json` | 檔案，**唯讀** | agent 不能改的 Claude Code 設定 |
| `/home/nonroot`、`/tmp` | tmpfs | agent 自己的狀態，重啟後消失 |
| 其他所有路徑 | 唯讀的根檔案系統 | agent 改不了自己的工具 |

秘密一律來自 `.env`（`env_file`），不要在 Dockerfile 裡用 `COPY` 或 `ARG` 放進去：映像裡的東西，任何拉得到映像的人都讀得到。

其他 agent 必須遵守的檔案也要唯讀掛載，例如某個 agent 的 managed policy，或 SSH 的 `known_hosts`。

不要掛載你的家目錄、`~/.ssh`、`~/.config/gh` 或 Docker socket：這些會把你自己的登入、甚至整台主機交給 agent。

## 任務留下的程序

任務結束時，Runner 會結束 agent 的 process group：先 SIGTERM，5 秒後 SIGKILL。離開了這個 group 的程序（用 `setsid` 啟動、在 agent 分離出去的 shell 裡用 `nohup` 啟動，或自行 daemonize 的工具，例如 dev server、測試用叢集）不在其中。所以 Runner 也會在每個 agent 的環境變數裡加上 `CUEFLOW_RUNNER_JOB=<job id>`，agent 啟動的所有程序都會繼承它。結束 process group 之後，Runner 會找出同一使用者底下仍帶著這個標記的程序，同樣 SIGTERM、5 秒、SIGKILL，有找到時記一行 `msg="leftover processes stopped" job=<id> count=<n> commands=<名稱>`。送出 SIGKILL 後 10 秒仍在執行的程序（卡在 kernel 裡、處於 D 狀態）就不再處理：Runner 記一行 `msg="could not stop leftover processes"`，附上它的 pid 和名稱，任務照樣結束。Runner 本身停止時，也會對還沒清乾淨的任務再做一次。

- 只在 Linux 上有效，Runner 讀的是 `/proc`。macOS 等其他平台照舊只結束 process group，離開 group 的程序會繼續執行。
- 清掉或換掉自己環境變數的程序（`env -i`、會重設環境的 daemon）沒有標記，會漏掉。
- 把自己設成 non-dumpable 的程序（例如 `ssh-agent`）讀不到環境變數，也會漏掉，而且不會有任何一行 log 提到它。
- 已結束的程序仍要由父程序回收；父程序不在了，就由 PID 1 回收。Runner 映像的 PID 1 是 [tini](https://github.com/krallin/tini)，會負責回收，compose 不需要 `init: true`。如果留著，tini 會在 Docker 的 init 底下以 PID 2 執行並登記為 child subreaper（映像裡設了 `TINI_SUBREAPER`），所以照樣會回收，tini 也不會印出警告。如果你用 `--entrypoint` 啟動映像，或在自己的映像裡讓 `cueflow runner run` 當 PID 1，請自己加上 init（`init: true`、`docker run --init`），否則這些程序會一直是 zombie，直到容器碰到 pids 上限、agent 再也啟動不了。

## 停止 Runner

收到 SIGTERM（`docker stop`、`docker compose down`、pull 之後重建容器）時，Runner 不再領新工作，讓執行中的任務先做完，最長等它的關機寬限期（`runner.json` 的 `shutdown_grace`，或 `CUEFLOW_RUNNER_SHUTDOWN_GRACE`，單位為秒，預設 20 分鐘）。時間到就取消還在跑的任務並以 0 結束；閒置的 Runner 會立刻結束。第二個 SIGTERM 會立刻取消任務，第三個則直接終止 Runner。

容器的停止逾時請比寬限期多一分鐘。否則容器會在排空到一半時被殺掉：什麼都不會回報，任務要等兩分鐘的租約到期，才以「runner stopped responding」失敗並重試，而以前它們幾秒內就會被取消。預設值都比寬限期短：

| 部署方式 | 預設停止逾時 | 設定 |
|---|---|---|
| Docker Compose | 10 秒 | `stop_grace_period: 21m`（在 `deploy/runner/docker-compose.yml`） |
| `docker run` / `docker stop` | 10 秒 | `docker run --stop-timeout 1260`，或 `docker stop -t 1260` |
| Kubernetes | 30 秒 | Pod spec 的 `terminationGracePeriodSeconds: 1260` |

等不了那麼久的話，把 `CUEFLOW_RUNNER_SHUTDOWN_GRACE` 設成至少比停止逾時少 60 秒，或設成 `0`，像以前一樣立刻取消任務。tini 會把訊號轉給 Runner。自己有 entrypoint 的衍生映像必須 `exec` cueflow（或把訊號轉給它），否則 Runner 收不到 SIGTERM。

## 不會變的部分

以 `ghcr.io/j75689/cueflow:runner` 為底的映像可以依賴下面這些。任何一項改變都算 breaking change：

- `/usr/local/bin/cueflow` 是 CueFlow 執行檔，映像以 tini 帶起 `cueflow runner run`（`ENTRYPOINT ["/usr/bin/tini", "--", "/usr/local/bin/cueflow", "runner"]`、`CMD ["run"]`）。在 `cueflow runner` 前面加上 tini 是相容的改變：`CMD ["run"]`、執行檔路徑、使用者、設定和子命令參數（`docker run <映像> register ...`）都和以前一樣，tini 會把訊號轉給 Runner，並把它的結束碼傳回來。換掉 entrypoint 的映像或部署（`--entrypoint`、Kubernetes 的 `command:`、衍生映像自己的 `ENTRYPOINT`）不會有 tini，跟以前所有映像一樣。
- Runner 從 `/config/runner.json` 讀設定（`CUEFLOW_RUNNER_CONFIG`）。
- `/work` 是工作目錄；允許 shell 時，agent 也在這裡作業。
- 映像以使用者 `nonroot` 執行，uid 與 gid 都是 65532，`HOME=/home/nonroot`。
- 有 `apt-get` 和 `npm`，衍生映像可以用 root 安裝套件。

下面這些在任何版本都可能改變：

- Debian 版本與 Node.js 主版本；
- 內建 ACP 橋接器的版本；
- 預裝套件的確切清單（git、gh、SSH client 之外）；
- 各 preset 的預設指令。

你的映像如果依賴其中任何一項，請釘 `<版本>-runner` 標籤。
