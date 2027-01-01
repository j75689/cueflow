# 外部 agent、Runner 與 MCP

CueFlow 的 agent 預設跑在內建的 LLM 工具迴圈上。另外有三種安排，共通點是 agent 仍然透過 CueFlow 的工具作業，所以草稿照樣進審核、不會由 agent 發布。

## 外部 agent（ACP）

agent 可以改由 Claude Code、Codex、Gemini CLI、OpenCode 或 Goose 執行任務，透過 [Agent Client Protocol](https://agentclientprotocol.com) 溝通，取代內建的 LLM 迴圈。新增一個「External agent (ACP)」runtime connector，再把它設為 agent 的 *Runtime* 即可。外部 agent 透過每次執行專屬的 MCP 端點使用 CueFlow 的工具；shell 與檔案存取預設拒絕，除非機器的擁有者允許（要當 coding agent 用請見 [deploy/runner](../../deploy/runner/README.md)，英文）。用 Claude Code 時可以使用 Claude 訂閱方案（`claude setup-token`，把 token 貼進 connector）。

**權限**：CueFlow 只能拒絕 agent 有來詢問的動作。agent 若提供名為 `default` 的 session mode（Claude Code、Gemini CLI），每次執行都會在送出 prompt 前切到這個模式，不管機器上的 `permissions.defaultMode` 設成什麼；切換失敗時該次執行會失敗。在這個模式下哪些動作會來詢問，仍由 agent 決定：例如 Google Antigravity 1.6.2 寫檔和搜尋網頁都不會詢問。要讓它寫檔前先詢問，請在執行它的機器上，把 `{"permissions": {"ask": ["write_file(*)"]}}` 寫進 `~/.gemini/antigravity-cli/settings.json`；搜尋則沒有任何設定能讓它先詢問，所以「Allow web」擋不住。Codex 沒有 `default`；除非機器允許 shell，否則會切到 `read-only`：改檔案或在沙箱外執行指令前會先詢問，但仍可直接在沙箱內執行只讀的指令。OpenCode、Goose 維持各自的模式。agent 沒有詢問的動作不會經過 CueFlow，在意的話請另外用 agent 自己的設定限制，或把它跑在容器裡（[deploy/runner](../../deploy/runner/README.md)，英文）。agent 被拒絕後若沒有再說任何話就結束，不算完成：任務會等待人處理，討論串裡會寫明被拒絕的動作。

Docker 要用 `agents` 映像（[docker.md](docker.md#映像版本)）；Cloud Run 上沒有 agent CLI，請改用 Runner。

**Gemini CLI**：Google 已在 2026-06-18 [停止個人帳號使用 Gemini CLI](https://developers.googleblog.com/an-important-update-transitioning-gemini-cli-to-antigravity-cli/)（免費、AI Pro、AI Ultra），只剩企業授權和付費 API key 可用。`gemini` preset 仍保留，但不再測試；而且 0.74.1 用不了 CueFlow 的工具，因為 Gemini CLI 在未信任的資料夾不會載入任何 MCP 伺服器。

**工具。** 每次執行專屬的 MCP 伺服器會在 `tools/list` 為 CueFlow 自己的每個工具加上 `_meta` `{"anthropic/alwaysLoad": true}`，
讓 Claude Code 一開始就載入，而不是延後到它的工具搜尋才找；搜尋沒找到時，agent 可能因此斷定 `web_search` 這類已授權的工具不存在。
`cueflow mcp-bridge` 會原封不動轉傳 `_meta`，self-driven agent 的 `/mcp` 每個工具都有。已連接的 MCP 伺服器（`mcp_server` connector）的工具
不帶 `_meta`，維持延後載入：大型伺服器否則每次執行都會塞滿 agent 的上下文。這沒有對應的設定。

每次 ACP 執行（本機或 Runner）的 prompt 開頭還會有一段說明：

> Tools in this run: `<CueFlow 的工具名稱>`. Tools from connected servers, unavailable if their server fails:
> `<connector 工具名稱>`. Your client may not have loaded them all; if one is missing, search its exact name
> before saying so.

第二句只在 agent 有已連接的伺服器時出現。若某個已連接的伺服器在執行開始時列不出工具，說明裡會連同它的工具名稱前綴一起列出，
例如 `Notes (notes__)`：「Connected servers that failed to list their tools at run start, whose tools may still be served under
these name prefixes: Notes (notes__); to find them, search the prefix.」前綴的規則見
[agentic-flow.md](agentic-flow.md#11b-外部工具mcp-server)。

**Effort。** agent 的 *Effort* 透過 ACP 類別為 `thought_level` 的 session 選項設定（claude-agent-acp 與 codex-acp 都以 select 提供），順序是選好模型之後、依模型設定後 agent 列出的等級，再設定權限模式。等級先比對值、再比對名稱，不分大小寫。agent 沒提供的等級會讓 run 失敗並列出可用的等級（「effort "max" is not offered by this agent for this model; available: low, medium, high」）；agent 或模型沒有這個選項時，以「this agent offers no effort setting for this model; leave Effort blank」失敗。agent 確認的等級和設定的不同時，run 也會失敗（「effort "high" was set but the agent confirmed "low"」）。這些失敗以及 agent 不提供的模型都不會 auto-recover：run 只失敗一次，任務帶著對話串裡的錯誤等人處理（設定等級的請求本身出錯則會重試）。留空則不設定。run 會記錄 agent 確認的等級。在 Runner 上，runner 的 `efforts` 釘住值優先（[runner-image.md](runner-image.md)）；這版之前的 runner 會忽略它（見 [agentic-flow.md](agentic-flow.md#65-effort)）。

Claude Code 自己的環境變數 `CLAUDE_CODE_EFFORT_LEVEL` 會蓋掉這個等級，而 run 上看不出來，所以設了 effort 的 agent 不會拿到這個變數，不論它來自機器、connector 還是 `runner.json`；effort 留空時照常傳入。寫在 Claude Code `settings.json` 的 `env` 區塊裡的，CueFlow 看不到，請從那裡移除。

**環境變數。** 外部 agent 與 stdio MCP 伺服器（`mcp_server` connector），不論在 CueFlow 主機或 Runner 上，
繼承的都是主機的環境變數扣掉 CueFlow 自己的設定：所有 `CUEFLOW_*` 與 `DATABASE_*` 變數都不會傳入，包括金鑰、
資料庫網址、admin 與 MCP token 以及它們的 `_FILE` 路徑。其他變數照常傳入，例如 `PATH`、`HOME` 與模型供應商的憑證
（`ANTHROPIC_*`、`AWS_*`、`GOOGLE_*`）。要刻意交給 agent 或伺服器某個值，請寫在 connector 的環境變數裡；
那些不論名稱一律傳入。

這只是過濾子程序繼承的環境變數，並不是隔離。以同一個 OS 使用者執行的子程序，仍可讀取伺服器的環境變數
（Linux 上的 `/proc/<pid>/environ`）與任何 `<NAME>_FILE` 路徑，也能用主機的雲端身分（metadata server、
Application Default Credentials）自己讀取 `gcpsm://` secret。在 CueFlow 主機上執行的 ACP agent 或 stdio MCP 伺服器
與伺服器共用 OS 使用者與雲端身分，請只在可信任的情況下使用；正式環境請在 [Runner](#在自己的機器上跑-agentrunner) 上跑 agent。

## 讓其他 agent 操作 CueFlow（MCP）

CueFlow 在 `/mcp` 提供 MCP 端點，讓外部 agent（Claude Code、Codex、Cursor⋯）幫你操作看板：查看 agent 與任務、建立並指派任務、留言（也就是回覆正在等你的 agent）、移動、啟動或停止任務，以及查看待審核的草稿。它不能核准或發布貼文，這一步仍然只在後台進行。

在 `deploy/.env` 設定 `CUEFLOW_MCP_TOKEN`（`openssl rand -hex 32`），重啟後以 Claude Code 為例：

```bash
claude mcp add --transport http cueflow http://localhost:3000/mcp \
  --header "Authorization: Bearer $CUEFLOW_MCP_TOKEN"
```

工具清單見 [api.md](../api.md#mcp-external-agents)（英文）。

## 在自己的機器上跑 agent（Runner）

**Runner** 是你自己的機器，像 CI 的 self-hosted runner 一樣替 agent 執行任務。它只對外連線，在本機用*自己的*憑證執行 agent CLI（Claude Code、Codex⋯），agent 仍然透過 CueFlow 的工具作業，所以草稿照樣進審核、不會自動發布。本機的 CueFlow 或別處的 CueFlow 都能用。

1. 後台 **Runners → Add runner**，複製畫面上的指令。
2. 在那台機器上（需要 `cueflow` 執行檔與 agent CLI）。每個 release 會附上 Linux 與 macOS（amd64、arm64）的執行檔，以及可用來驗證它的簽章；
   下載與驗證步驟見 [Verifying a release](../../SECURITY.md#verifying-a-release)（英文），驗證後把檔案放進 `PATH`：
   ```bash
   sudo install -m 0755 "cueflow-$OS-$ARCH" /usr/local/bin/cueflow
   cueflow version                                   # cueflow X.Y.Z
   ```
   第一個附簽章執行檔的 release 之前的版本沒有這些檔案，請改從原始碼建置（`make build` 會產生 `bin/cueflow`）。接著註冊並執行：
   ```bash
   cueflow runner register --url http://localhost:3000 --token cfreg_... --name mbp
   cueflow runner run
   ```
3. 在 **Connectors** 新增 **Runner pool**（標籤 `claude-code`），再把它選為 agent 的 *Runtime*。有多個標籤時，
   *Match labels* 決定 Runner 要全部都有（`all`，預設）還是有其中一個就好（`any`）。
   多台 Runner 都符合時，在 Runners 頁面（或 *Add runner* 的選填 Priority 欄位）把應該優先接工作的機器的 **Priority** 調高（-100..100，預設 0；升級前就存在的 Runner 為 0）。較低優先的
   Runner 只在較高優先的都已達並行上限、離線或停用時，或 job 已等待 30 秒後才會接手。較高優先的 Runner 只要還有一個空位，
   就會保留所有它符合的 job，所以一次湧入多個 job 時，較低優先的要等較高優先的額滿後才接手其餘的。優先的 Runner 的 `poll_interval` 請保持在 30 秒以內。

本機政策優先：Runner 自己的 `runner.json` 只能縮小伺服器的要求（允許的 preset、禁用網路、要執行的指令、ACP 登入方式），`cueflow runner status` 可檢查連線，在後台撤銷 Runner 會立即讓它停止。CueFlow 放在 Cloudflare Access 後面時，註冊時帶上 service token 的 header（`register --header 'CF-Access-Client-Id: ...'`），之後每個請求都會帶上，而且不會交給 agent。細節與範例見 [api.md](../api.md#runners)（英文）。

### 更新 Runner

Runners 頁面會標出比伺服器舊的 Runner，按 **Update now** 會要它改用伺服器的版本。Runner 從 GitHub 下載該版的 `cueflow-<os>-<arch>`，
驗證 `SHA256SUMS` 的簽章與檔案的 checksum，執行 `<新執行檔> version`，再以 Runner 自己的參數、環境變數與工作目錄執行
`<新執行檔> runner run -check`：它讀取參數與 `runner.json` 後就結束。新版本若無法以這個 Runner 的設定啟動，更新會在這一步以它的錯誤訊息失敗，
不會替換任何東西。接著 Runner 讓執行中的 job 做完，把新執行檔換上（舊的留作 `cueflow.prev`），並以相同參數重新啟動。新版本若兩分鐘內沒有任何
claim 得到回應，或一直啟動失敗（第三次啟動，在讀取 `runner.json` 之前就計數），Runner 會把 `cueflow.prev` 換回來，並回報 *rolled back* 與最後的錯誤。
失敗或已回滾的更新不會自己重試，要再按一次 Update now。細節見英文版的 [Updating a runner](../external-agents.md#updating-a-runner)。

- 升級須知：替換前的檢查由負責更新的 Runner 執行，啟動次數則由新版本計算。沒有這兩項的舊 Runner（早於加入 `-check` 的版本）照舊更新，兩者都沒有。新版本若不認得 `-check`，仍會更新，並在 Runner 的日誌留下警告（`the new version cannot check this runner's config before the swap; updating without`）。
- 不涵蓋的情況：新版本通過了替換前的檢查，卻在啟動時、`runner run` 解析參數之前就失敗（例如只在服務管理器底下才發生的 Go 套件初始化當機），
  服務管理器會一直重新啟動它，而不會回滾。請手動把 `cueflow.prev` 換回執行檔的位置，再按一次 Update now 重試。

想讓 agent 碰不到你自己的登入，可以把 Runner 放進容器：它只拿到專屬的 Claude token、另給的 GitHub token 和乾淨的工作目錄，見 [deploy/runner](../../deploy/runner/README.md)（英文）。要在那個容器裡加工具或其他 agent CLI，見 [runner-image.md](runner-image.md)。

## 自主驅動的 agent

agent 也可以完全自己控制：把它的 Runtime 設為 **External (self-driven)**，在 agent 編輯頁建立 agent token，再用任何 MCP client 帶著 token 連 `/mcp`。agent 用 `claim_task` 領自己的任務，並使用同一套工具。詳見 [api.md](../api.md#runners)（英文）。
