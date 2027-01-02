# Agentic Flow 設計

> English: [docs/agentic-flow.md](../agentic-flow.md)

> 這份文件說明 CueFlow 的 agent 團隊怎麼理解需求、分工、執行、和人協作。
> 整體系統架構見 [architecture.md](architecture.md)；相關 API 見 [api.md](../api.md) 的 Agents / Tasks / Schedules 段落。

## 1. 目標與定位

使用者用一句話交代事情（像跟 Grok bot 對話），由一組各有專長的 agent 自動完成：理解需求、拆解工作、分派給隊友、蒐集資料、寫草稿、設定定時工作，最後回報成果。整個過程攤在看板上，人可以隨時介入。

設計上有三條底線：

1. **Agent 不能發文。** 草稿一律進審核佇列，只有人能核准。這是 PRD 的 Human-in-the-loop 原則，也是安全模型的基礎。
2. **一切可見、可接手。** Agent 的每個想法、工具呼叫、結果都寫進任務對話串；人可以回覆、改指派、拖卡片、停止。
3. **有界。** 回合數、子任務、草稿數、委派深度、排程頻率都有上限，避免失控的迴圈與費用。

## 2. 核心概念

```mermaid
flowchart LR
    Human(("人")) -->|"Command / 看板 / 回覆"| Task["任務（Task）<br/>看板上的一張卡"]
    Task -->|"指派"| Agent["Agent（角色）<br/>人設 + 能力 + LLM + 記憶"]
    Agent -->|"執行（Run）"| Tools["工具<br/>依能力開放"]
    Tools -->|"create_subtask"| Sub["子任務"] -->|"指派"| Mate["隊友 Agent"]
    Tools -->|"create_post_draft"| Draft["貼文 deliverable → 待審"]
    Tools -->|"schedule_task"| Sched["排程"] -->|"定時建立"| Task
    Agent -->|"對話串"| Thread["Thread<br/>訊息 / 工具呼叫 / 提問 / 結果"]
    Thread --> Human
```

| 概念 | 說明 |
|---|---|
| **Agent（角色）** | 名稱、slug（用於 `@mention` 與委派）、頭像、角色類型、描述（給隊友看的自我介紹）、instructions（人設與長期指示）、能力、LLM／搜尋／來源 connector、語言、平台、回合上限 |
| **能力（Capability）** | 工具的權限群組。Agent 只看得到自己能力範圍內的工具 |
| **任務（Task）** | 看板上的卡片：標題、描述、狀態、優先度、標籤、指派對象、父任務、結果 |
| **對話串（Thread）** | 任務底下的訊息流，包含人和 agent 的發言、工具呼叫與結果、系統狀態、提問、最終結果 |
| **執行（Run）** | Agent 處理任務的一次工作階段；一個任務可以有多次執行（例如等待子任務後被喚醒） |
| **記憶（Memory）** | Agent 跨任務保存的筆記（偏好、事實、決定），每次執行時帶入最近 30 筆 |
| **排程（Schedule）** | cron 定時為某個 agent 建立任務 |

## 3. 預設團隊

第一次啟動且尚無任何 agent 時，系統只會自動建立一個角色：Chief（`internal/crew/defaults.go`），可以在 UI 修改；其餘的隊友由你自己新增：手動建，或匯入一份**範本團隊**：一個 JSON 檔，用法和 Grafana 的 dashboard 一樣（Agents 頁的 *Import team*；*Export team* 可以把現有 org 匯出成一份）。Repo 附了 [`templates/social-content.json`](../../templates/social-content.json)，就是下表的研究員、文案與編輯；另外還有 [`templates/developer-team.json`](../../templates/developer-team.json)，一支軟體開發團隊（產品經理、tech lead、架構師、工程師、reviewer、QA、技術文件），說明在 [templates/README.md](../../templates/README.md)（英文）：

| 角色 | slug | 能力 | 職責 |
|---|---|---|---|
| 🧭 Chief（總管，自動建立） | `chief` | planning, delegation, memory, research, sources, post_deliverables, deliverables | 對外窗口：理解需求、拆解、委派給你新增的 agent（沒有合適的就自己做）、設定排程、彙整回報；回合上限 16 |
| 🔎 Researcher（研究員，範例範本） | `researcher` | research, sources, memory | 蒐集與查證資訊，產出附來源的重點摘要 |
| ✍️ Writer（文案，範例範本） | `writer` | post_deliverables, imaging, research, sources, memory | 依平台風格寫草稿 |
| 🧐 Editor（編輯，範例範本） | `editor` | post_deliverables, memory | 檢查待審草稿的事實、語氣與規範並修稿（不能核准） |

預設角色的名稱與 instructions 都是英文；agent 回覆與撰寫草稿使用的語言由各角色的 `language` 設定決定（預設英文 `en`）；想讓 agent 用繁體中文工作，把該角色的 Language 改成 `zh-TW` 即可。

## 4. 能力與工具

| 能力 | 工具 | 說明 |
|---|---|---|
| （全體） | `add_comment` | 在對話串發進度 |
| | `ask_human` | 提問並暫停，等人回覆（終止本次執行） |
| | `complete_task` | 回報成果並結束（終止本次執行） |
| | `write_file` | 把文字存成這個任務的檔案（新建或取代）；檔案在被讀取前不會進入對話 |
| | `read_file` | 讀這個任務或其上層任務的檔案，從某個字元位置起最多 30,000 字；會告知檔案總長度，讓 agent 分段讀。要讀直屬子任務的檔案，用 `task` 帶入該任務編號（選填；只給檔名絕不會解析到子任務的檔案） |
| | `list_files` | 列出這個任務能讀的檔案：自己的、上層任務的，最後是直屬子任務的（標示 `from subtask #N`）（最多 100 個，其餘只顯示數量） |
| research | `web_search` | 透過 SearXNG / Tavily 搜尋 |
| | `read_url` | 讀公開網頁（擋內網，見 §10） |
| sources | `search_materials` | 搜尋 RSS / 信件已收集的素材（agent 勾選的來源，沒勾就是全部） |
| | `fetch_sources` | 立刻從來源 connector 抓最新內容 |
| post_deliverables（UI 上叫 Drafting） | `create_post_draft` | 為單一平台建立一件 `post` deliverable（可帶 Threads 的 `topic`、`link` 連結卡、預定發布時間 `publish_at`，以及 `media_urls`，例如工具 render 出來的影片），直接進 `PENDING_REVIEW` |
| | `list_posts` | 列出貼文 deliverable 與審核狀態 |
| | `revise_draft` | 修改仍在 `DRAFT` / `PENDING_REVIEW` 的草稿（稽核紀錄記為 agent） |
| imaging | `generate_image` | 用第一個啟用中的圖片生成 connector 生圖，並附到還能編輯的草稿上（預設用草稿的 `image_prompt`）。生圖要花錢，每次執行最多 2 張 |
| deliverables | `create_deliverable` | 送出任一已註冊 kind 的 deliverable（預設 `document`）給人審核，直接進 `PENDING_REVIEW` |
| | `list_deliverables` | 列出這個 org 的 deliverable 與狀態 |
| | `get_deliverable` | 讀取一份 deliverable 的全文：標題、狀態、審核意見與內容，每次最多 30,000 字元，用 `offset` 分頁 |
| | `revise_deliverable` | 修改仍在 `DRAFT` / `PENDING_REVIEW` 的項目（稽核紀錄記為 agent） |
| delegation | `create_subtask` | 建立子任務並指派給隊友（立即開始） |
| | `list_agents` | 列出可委派的隊友 |
| | `wait_for_subtasks` | 暫停，等所有子任務完成後被喚醒（終止本次執行） |
| planning | `list_tasks` / `get_task` | 查看看板任務 |
| | `create_task` | 建立獨立任務（非子任務） |
| | `schedule_task` / `list_schedules` / `pause_schedule` | 管理定時任務 |
| memory | `remember` / `search_memory` | 寫入／搜尋長期記憶 |

**工具權限是三層防護：**

1. **宣告層**：送給 LLM 的工具清單只包含該 agent 能力內的工具。
2. **執行層**：模型若呼叫清單外的工具（例如被誘導呼叫發布器的 `create_post`），runner 會直接回傳錯誤結果「Tool is not available to you」，並記錄在對話串。
3. **發布層**：即使未來有人誤把發布器接進 agent，agent 執行時的 context 帶有 `guard.WithAgent` 標記，`guardedPublisher` 一律拒絕。

## 5. 任務狀態機

```mermaid
stateDiagram-v2
    [*] --> BACKLOG: 建立（未指派）
    [*] --> TODO: 建立（已指派 agent）
    BACKLOG --> TODO: 指派並拖到「待辦」
    TODO --> IN_PROGRESS: runner 認領（僅系統）
    IN_PROGRESS --> REVIEW: complete_task / 純文字回覆（人建立的任務）
    IN_PROGRESS --> DONE: complete_task（agent 建立的子任務）
    IN_PROGRESS --> BLOCKED: wait_for_subtasks
    IN_PROGRESS --> WAITING_HUMAN: ask_human / 回合用盡 / 執行失敗 / 被停止
    IN_PROGRESS --> TODO: 執行中有人留言 → 結束後重跑
    BLOCKED --> TODO: 所有子任務完成（自動）
    WAITING_HUMAN --> TODO: 人回覆 / 按 Run
    REVIEW --> TODO: 人回覆要求修改
    REVIEW --> DONE: 人確認
    DONE --> TODO: 人回覆追加需求
    TODO --> CANCELED
    BACKLOG --> CANCELED
```

| 狀態 | 看板欄位 | 意義 |
|---|---|---|
| `BACKLOG` | Backlog | 想法，尚未開始 |
| `TODO` | 待辦 | 準備好了；有指派 agent 的話會被自動認領 |
| `IN_PROGRESS` | 進行中 | Agent 正在執行（只能由系統設定，人不能拖進來） |
| `BLOCKED` | 等待中 | 等子任務完成 |
| `WAITING_HUMAN` | 等待中（needs you） | Agent 提問、執行失敗、或回合用盡 |
| `REVIEW` | 待確認 | Agent 完成，等人檢查成果 |
| `DONE` / `CANCELED` | 完成 / 隱藏 | 結束 |

和 deliverable 狀態機不同，任務狀態對人是寬鬆的：看板上可以自由拖動（除了「進行中」）。嚴格的部分是 agent 結束時：只有在任務**仍是 `IN_PROGRESS`** 時才會套用新狀態（`SetTaskStatusIf`）；如果人在 agent 執行中把卡片拖走，agent 的結果會寫進對話串，但不會把卡片拉回去。

看板的 **List** 檢視（Board → *List*，或 `/board/?view=list&status=<column>`，`<column>` 為 `backlog`、`todo`、`progress`、`waiting`、`review`、`done` 或 `canceled`）一次以列表顯示一個欄位，用分類標籤切換；搜尋框與 agent 篩選和看板一樣適用。和看板不同，Done 與 Canceled 也會顯示 14 天以前完成的卡片，方便批次移動或刪除舊卡片。列表每頁 100 張卡片（*Previous* / *Next*，網址帶 `&page=N`），搜尋框也會比對描述。Done 依完成時間由新到舊排列；Canceled 依卡片最後一次進入 Review 或 Done 的時間由新到舊排列，從未進入過的則依最後更新時間（對話串新增訊息也算）。勾選卡片（或 *Select all*，勾選本頁所有卡片）後選 **Move to…**（Backlog、To do、Review、Done 或 Canceled）或 **Delete**；每張卡片都和單獨移動或刪除時一樣處理（`POST /api/v1/tasks/bulk`，見 [api.md](../api.md#tasks-kanban-board)，英文）。規則也相同：執行中的卡片要先停止才能移動。

## 6. 一次執行（Run）的生命週期

```mermaid
sequenceDiagram
    participant C as Crew Runner
    participant DB as PostgreSQL
    participant L as LLM Connector
    participant T as Tools
    participant B as Event Broker → UI

    C->>DB: ClaimTodo：TODO → IN_PROGRESS、lease = now+2m（SKIP LOCKED，依優先度）
    C->>DB: StartAgentRun
    C->>C: 啟動 heartbeat（每 40 秒延長租約）
    C->>DB: 讀取 agent、隊友、記憶、任務、父任務、子任務、草稿、對話串
    C->>C: 組 system prompt + 任務簡報（brief）
    loop 直到終止工具 / 純文字回覆 / 回合用盡
        C->>L: Chat(system, messages, tools)
        L-->>C: 文字 + tool calls
        C->>DB: 文字寫入對話串（kind=message）
        loop 每個 tool call
            C->>DB: tool_call
            C->>T: 執行（權限檢查）
            T-->>C: 結果或錯誤
            C->>DB: tool_result（截斷 2000 字顯示，餵回模型上限 32000 字）
        end
        C->>B: task.message
    end
    C->>DB: FinishAgentRun（回合數、工具次數、token）
    C->>DB: SetTaskStatusIf(IN_PROGRESS → 新狀態)
    C->>B: task.updated
    C->>C: 若為子任務完成 → 檢查父任務是否可恢復
```

### 6.1 無狀態執行

每次執行都**從頭重建上下文**，不重播上一次執行的原始 LLM 訊息：

- **System prompt**：通用工作守則 + 角色描述 + 委派守則與隊友名單（有 delegation 能力時）+ 排程守則（有 planning 時）+ 該角色的 instructions + 最近 30 筆記憶 + 目前時間。
- **任務簡報（第一則 user 訊息）**：任務標題、優先度、標籤、期限、描述、父任務、所有子任務與其結果、上一個 run 交接時留下的交接筆記（§6.3）、任務的檔案（檔名與第一行，不含內容）、已產生的草稿，以及對話串最近 60 則（工具結果壓縮到 500 字）。

好處：
- 跨 provider 無痛：不需要保存各家 LLM 的原生訊息格式；同一個任務中途換 LLM 或換 agent 都能接著做。
- 人在對話串的回覆、隊友的子任務結果、系統訊息，自然成為下一次執行的上下文。
- 單次執行內仍保留原生格式（例如 Anthropic 的 thinking block 會原樣回傳），工具迴圈不會失真。

### 6.2 結束條件與狀態對應

| 結束原因 | 寫入對話串 | 新狀態 | 執行紀錄 |
|---|---|---|---|
| `complete_task` | `result` | 人建立的任務 → `REVIEW`；agent 建立的子任務 → `DONE` | SUCCEEDED |
| 純文字回覆（沒有呼叫工具） | `result` | 同上（視為完成，適合問答類任務） | SUCCEEDED |
| `ask_human` | `question` | `WAITING_HUMAN` | SUCCEEDED |
| `wait_for_subtasks` | 系統訊息 | `BLOCKED`（若子任務其實都已完成則立即回到 `TODO`） | SUCCEEDED |
| 回合用盡 | 系統訊息（說明可回覆繼續或調高上限） | `WAITING_HUMAN` | FAILED |
| context 達到交接點（§6.3） | 交接筆記（有標示）與系統訊息 | `WAITING_HUMAN` | SUCCEEDED |
| 超過 context 上限 | 系統訊息（說明該縮減什麼，或回覆後以新的 run 繼續） | `WAITING_HUMAN` | FAILED |
| LLM／設定錯誤 | 系統訊息（含錯誤原因） | `WAITING_HUMAN` | FAILED |
| 被人停止（按 Stop、拖走或改派卡片，在任何 instance 上） | 「Stopped.」 | `WAITING_HUMAN` | CANCELED |
| 內建 loop 用完一次雲端 delivery 的時間（見下） | 系統訊息 | `TODO`，以新的 run 繼續（連續最多 5 次，中間的 Auto-recover 重試略過不算，之後 `WAITING_HUMAN`） | SUCCEEDED（`continued`） |
| 其他原因結束（伺服器停止、delivery 的請求被切斷） | 系統訊息（說明中斷，可回覆繼續） | `WAITING_HUMAN` | FAILED |
| 程序重啟、租約過期 | 系統訊息（說明中斷） | `WAITING_HUMAN` | FAILED |
| 暫時性失敗（LLM 或連線錯誤、runner 遺失或沒人接、runner／ACP 的不明錯誤（agent 不提供的 effort 或模型除外）、中斷、租約過期）且開啟 **Auto-recover**（§6.4） | 原本的系統訊息，再加「Auto-recover k of n: a fresh run starts in …」 | `TODO`，等退避時間過後才可認領 | FAILED（`retry`） |
| 同上，但已超過 agent 的 Auto-recover 上限 | 原本的系統訊息，再加「Auto-recover gave up after n attempts in a row」 | `WAITING_HUMAN` | FAILED |

**雲端 delivery**（`CUEFLOW_QUEUE=cloudtasks`）：一次執行跑在一個 Cloud Tasks delivery 裡，也就是一個 HTTP 請求，Cloud Tasks 和 Cloud Run 都會在 30 分鐘後切斷它。一個 delivery 只在前 20 分鐘認領新工作。內建 loop 過了 25 分鐘就不再開新回合，改由下一個 delivery 以新的 run 繼續（和一般 run 一樣從 brief 與對話串開始）。跑在 runner 上的 run 會在 28 分鐘時交棒：runner 上的 agent 繼續工作，下一個 delivery 接著看同一個 job，所以長時間的 QA 或建置不會被請求上限砍掉。直接在 CueFlow 主機上跑的 ACP agent 無法交棒，超過 30 分鐘會被中斷。

**執行中有人留言**：runner 不會打斷正在跑的 LLM 呼叫，而是在結束時檢查「本次執行開始後是否有人類訊息」。如果有，就不套用完成狀態，改回 `TODO` 立即重跑，讓新的留言被處理（被停止或失敗時除外；第一輪就超過 context 上限時也不重跑，因為重跑只會重複同樣的結果）。

**通知**：一次執行結束後，若任務停在需要人處理的狀態（`REVIEW` 或 `WAITING_HUMAN`：待審核、提問、等待核准、交接後停下、執行失敗，或因重啟被中斷），CueFlow 會透過該 org 選定的 notifier connector（**Manage orgs → Alerts**；Telegram 或 email）發一則訊息，內容包含 org、任務、agent、原因，以及任務連結（由 `CUEFLOW_PUBLIC_URL` 組成）。被人停止、因子任務而 `BLOCKED`、agent 建立的子任務結束為 `DONE`，以及因執行中留言而重新排入的執行，都不會發。發送採盡力而為（15 秒逾時，失敗只記 log）；停用該 notifier connector 即可靜音。由 Auto-recover 重試的失敗改發一則它自己的通知（§6.4）。

### 6.3 context 快滿時交接

run 的對話歷史只往後加（已送給模型的內容不會被截斷），所以長時間的 run 會一直長大，直到接近模型的上限。最新一次的 prompt 達到交接點（預設為已知上限的 80%，`CUEFLOW_CONTEXT_HANDOFF`）時：

1. crew 在對話最後加一則訊息，請 agent 用 `write_file` 寫一份交接筆記存成 `handoff.md`（做了什麼、確認過的事實與決定、還剩什麼、先讀哪些任務檔案），然後停下。先前的回合照原樣送出。
2. 筆記存好後 run 就結束：對話串會貼一則指向筆記的訊息（標示為 *hand-off*，點擊可開啟檔案），任務等待人處理。只有在請求之後寫的筆記才算數。如果 agent 改用文字回覆，那段文字就是筆記；如果它繼續呼叫工具，會再給一輪，之後 run 結束並說明沒有寫筆記。就算交接點剛好落在 run 允許的最後一輪，也會提出請求：寫筆記的回合可以超過回合上限。
3. 人審閱後回覆，可以附上修正，也可以只說繼續。新的 run 的 brief 一開始就有「Hand-off from the previous run」區段，引用這份筆記（完整內容在 `handoff.md`），後面照常接對話串。舊的對話完全不會重播。筆記只會出現在交接後的下一個 run，不會出現在之後每一次的 brief 裡。

**不等人審核。** 開啟 **Auto hand-off** 的 agent（`auto_handoff`，預設關閉，只適用內建 runtime）在筆記存好時會跳過第 3 步：任務直接回到 `TODO`，新的 run 從筆記開始；筆記一樣會貼到對話串，也會在新 run 的 brief 裡引用。連續最多 3 次交接會這樣自動繼續，第 4 次會停下來等人，並說明原因。計數依任務的 run 紀錄計算，只算最近連續自動繼續的交接：有一次交接停下來等人（之後讓任務繼續的一定是人，不論是回覆、拖曳卡片還是 Run now）、有 run 以其他方式結束，或有人留言，計數就重新開始。Auto-recover 重試的 run（`retry`，§6.4）會略過不算，所以中間夾著重試不會讓計數重來。沒有寫筆記的交接（agent 不理會請求）一律等人處理。使用外部 runtime 的 agent 不能開啟這個設定。

run 要比它的第一個 prompt 多長出模型上限的十分之一，才會交接。如果太早就達到交接點（brief 或筆記很大、模型上限很小），新的 run 一開始也幾乎一樣滿，只會再交接一次，所以這個 run 只會說明一次，然後照常繼續。不知道模型上限時不會交接；真的用完時，run 會以超過 context 上限的訊息結束。

### 6.4 Auto-recover

agent 的 **Auto-recover** 設定（`auto_recover`，0–10，預設 0 = 關閉；適用內建、runner 與 ACP runtime，不適用自行回報 run 的外部 self-driven agent）是「因暫時性原因而失敗的 run，連續最多幾次會自動重新開始，而不是等人處理」。在 **Agents** 頁打開該 agent，填寫 **Auto-recover** 欄位（外部 runtime 不會顯示這個欄位）；也可以用 `PATCH /agents/{id}` 或在 team template 裡帶 `auto_recover`（超出 0–10 的值會被夾到範圍內）。暫時性的失敗是指：內建模型呼叫失敗（context 滿了除外；目前 4xx 錯誤也算）、runner job 遺失、runner 停止回應或在 queue 逾時內沒有 runner 接手、runner 或 ACP agent 以錯誤結束、run 被中斷（伺服器停止、delivery 被切斷），或租約過期。不算暫時性的：回合用盡、context 滿了、模型的輸出上限、外部 agent 逾時或拒絕、ACP agent 不提供的 effort 或模型（§6.5）、設定錯誤，以及被人停止。

- 任務回到 `TODO` 並設定 `tasks.retry_at`：在那之前認領會跳過它。退避時間從 30 秒開始，每次加倍，最長 10 分鐘。新的 run 和一般 run 一樣從任務、對話串與檔案開始（§6.1）。留言會讓它立刻執行，按 Run 也是；按 Stop 則停在 `WAITING_HUMAN`。
- 例如 `auto_recover` 設為 3：連續三次失敗會分別在 30s、1m、2m 後重新開始；第四次就等人處理，並顯示「Auto-recover gave up after 3 attempts in a row」。
- 計數依任務的 run 紀錄計算，只算最近連續記為 `retry` 的 run。超過上限的那次失敗保留自己的結果，所以會結束這一串；其他任何結果與有人留言也一樣。人移動任務也會讓計數重來（`tasks.recover_reset_at`）：在看板、List 檢視或放棄重試後改變狀態，以及按 Run（按過 Stop 之後，或任務已在 `TODO` 等退避時）。重送目前狀態的寫入，或只改標題等其他欄位，都不會重來。交接與 delivery 接續的計數會略過 `retry` 的 run，所以它們的上限（3 與 5）仍然限制得住在它們與失敗之間來回的任務。
- **通知**：每次失敗一則，取代原本那則。「❌ Run failed, auto-recovering」（中斷的 run 或租約過期則為「⚠️ Interrupted, auto-recovering」）內容是「Auto-recover k of n: retrying in …」加上退避時間；超過上限時是「🛑 Run failed, auto-recover gave up」。恢復後成功的 run 照常發它自己的通知。
- **升級**：migration 0027 會在啟動時執行，新增 `agents.auto_recover`（所有既有 agent 都是 0，設定之前行為不變）、`tasks.retry_at` 與 `tasks.recover_reset_at`。migration 只會往後加：退回舊版 binary 時這些欄位仍會留著，而舊版會立刻認領正在等退避的任務。

### 6.5 Effort

agent 的 **Effort**（`effort`）是它思考的強度：`low`、`medium`、`high`、`xhigh`、`max`，或供應商、agent CLI 自己定義的等級（例如 OpenAI 的 `none`）。在 **Agents** 頁設定（欄位會建議常用等級，外部 runtime 不會顯示），或用 `PATCH /agents/{id}`、team template 設定。留空時行為和以前一樣：用 connector 的設定，沒有就用供應商或 CLI 的預設值。所以同一個 connector 上的兩個 agent 可以用不同的強度思考。

實際採用的等級，優先順序由高到低：runner 針對該 preset 釘住的值（`runner.json` 的 `efforts`）、agent 的設定、connector 的設定（只有內建 runtime）、供應商或 CLI 的預設值。

| Runtime | 設定方式 |
|---|---|
| `anthropic`（以及 Bedrock、Vertex 上的 Claude） | `output_config.effort`：agent 的設定，沒有就用 connector 的（預設 `high`）。`low`、`medium`、`high`、`xhigh`、`max` 以外的等級會在呼叫前就讓 run 失敗並列出這些等級；模型不接受的等級則以供應商的錯誤失敗 |
| `openai` 與相容服務、`gemini_vertex` | Chat Completions 送 `reasoning_effort`，Responses API 送 `reasoning.effort`：agent 的設定，沒有就用 connector 新增的 **Effort** 欄位；兩者都空白時完全不送，因為有些模型與本機伺服器不接受這個參數。被拒絕時呼叫就失敗，絕不會拿掉它重送。GPT-5.6 與 GPT-6 的說明見下方 |
| `acp_agent`、`runner_pool` | agent 的 `thought_level` session 選項，在選模型之後（等級依模型而定）、設定權限模式之前設定，見 [external-agents.md](external-agents.md#外部-agentacp) |

等級絕不會被悄悄換成別的。run 會在模型旁記下它實際用的 effort（任務頁、`AgentRun.effort`）：內建 run 是有模型呼叫成功套用時的解析後等級，ACP 則是 agent 確認的等級。connector 在呼叫前就知道等級不支援時（`anthropic`），失敗的 run 不會 auto-recover；`acp_agent` 與 `runner_pool` 上 agent 不提供該等級或模型、或確認的是別的等級時也不會：在 `acp_agent` 上每次 run 都會以同樣方式失敗；在 `runner_pool` 上則由執行該 job 的 runner 判斷（依它自己的 agent 版本與 Models／Efforts 釘選），任務直接進入 `WAITING_HUMAN`，不會改由 pool 裡的其他 runner 再試。pool 裡的 runner 設定不一致時，請讓它們一致，或選每個 runner 都提供的模型與等級。供應商回 400，以及 ACP agent 在設定等級的請求本身回錯誤，則算一次失敗的呼叫（§6.4）。Effort 不會改變工具、核准或發布的任何規則。

- **`openai` connector 上的 GPT-5.6 與 GPT-6**：在 Chat Completions 上，這些模型不接受 function tools 搭配大多數 effort 等級（「Function tools with reasoning_effort are not supported for gpt-5.6-sol in /v1/chat/completions」），有些 GPT-6 模型連 effort 留空都不接受工具（見 [Microsoft 的表格](https://learn.microsoft.com/en-us/azure/foundry/openai/how-to/reasoning)）。因此 connector 的 **API** 欄位預設為 `auto`，對 OpenAI（`api.openai.com`）與 Azure 的 v1 端點改用 Responses API，在那裡工具與 effort 可以一起用。每次回答帶回的 reasoning 項目會以加密形式原封不動地送回同一個 run 的下一次呼叫，供應商端不保存任何內容。設成 `chat` 的 connector、Azure 的舊版端點（有填 API version）以及相容服務仍用 Chat Completions，上述限制照舊。connector 的測試會帶一個工具和 connector 的 effort，所以抓得到這個問題。
- **升級 `openai` connector**：不需要 migration；沒有 **API** 欄位的 connector 等同 `auto`。升級後，既有直接連到 OpenAI 的 connector（provider 為 `openai`，base URL 空白或在 `api.openai.com`）與 API version 空白的 Azure connector 會改呼叫 `/responses`，不再是 `/chat/completions`。想維持 Chat Completions，把 **API** 設為 `chat`。base URL 是其他網址的 connector 仍用 Chat Completions。見 [builtin-connectors.md](builtin-connectors.md#openai-connector-的-api-欄位)。
- **升級**：migration 0031 會在啟動時執行，新增 `agents.effort` 與 `agent_runs.effort`，既有資料都是 `''`，設定之前行為不變。這版之前的 runner 會忽略 job 的 effort、也不回報：run 照常以 agent 的預設值進行，不記錄 effort，對話串會出現「The runner did not confirm effort high (it may predate effort support); the agent used its default.」。更新 runner 後才會套用。這項修正之前的 runner 會把 agent 不提供的等級或模型當成一般錯誤回報，所以開啟 Auto-recover 時那次 run 仍會像以前一樣重試；runner 協定沒有改變，較新的 runner 搭配較舊的伺服器也一樣。

## 7. 委派與恢復

```mermaid
sequenceDiagram
    actor H as 人
    participant Chief as 🧭 Chief（#1）
    participant R as 🔎 Researcher（#2）
    participant W as ✍️ Writer（#3）

    H->>Chief: 「幫我寫一篇關於 MCP 的 Threads」
    Note over Chief: Run 1
    Chief->>R: create_subtask #2「研究 MCP 最新消息」
    Chief->>Chief: wait_for_subtasks → BLOCKED
    Note over R: 自動認領 #2
    R->>R: search_materials / web_search / read_url
    R-->>Chief: complete_task → #2 DONE（agent 建立的子任務不需人確認）
    Note over Chief: 所有子任務完成 → #1 回到 TODO<br/>對話串附上子任務結果
    Note over Chief: Run 2
    Chief->>W: create_subtask #3「寫 Threads 草稿（附研究結果）」
    Chief->>Chief: wait_for_subtasks → BLOCKED
    W->>W: create_post_draft → 草稿進審核佇列
    W-->>Chief: complete_task → #3 DONE
    Note over Chief: Run 3
    Chief-->>H: complete_task → #1 REVIEW「草稿已送審，請到 Deliverables 核准」
```

規則：

- 子任務一建立就是 `TODO` 並已指派，runner 會立即認領，每個 org 同時最多 3 個任務並行，跨所有 instance 合計（org 自己的上限，未設定時用 `CUEFLOW_AGENT_CONCURRENCY`）。
- 父任務呼叫 `wait_for_subtasks` 後進入 `BLOCKED`。之後只要任一子任務進入 `DONE` / `REVIEW` / `CANCELED`（不論是 agent 完成還是人在看板上拖的），系統就會檢查是否所有子任務都已結束；是的話，把子任務結果摘要寫進父任務對話串，並將父任務移回 `TODO`。
- 子任務若卡在 `WAITING_HUMAN`（例如 Researcher 有問題要問），父任務會一直保持 `BLOCKED`，直到人處理完。
- 委派最多 3 層（根任務 → 子任務 → 孫任務），孫任務不能再往下委派。

## 8. 人機協作

| 人的動作 | 系統行為 |
|---|---|
| 在 Command 送出需求 | 建立指派給所選 agent（預設 Chief）的 `TODO` 任務，開啟任務頁 |
| 在看板新增卡片並指派 | 指派了 agent 就從 `TODO` 開始，否則進 `BACKLOG` |
| 把卡片拖到「待辦」 | 有指派 agent 就自動開始 |
| 在 List 檢視移動或刪除勾選的卡片 | 把有指派的卡片移到 To do 前會先確認，並說明有幾個 agent 會開始工作；Delete 前會先確認，並說明有幾個子任務會一起刪除、幾個執行中的 agent 會被停止。沒能變更的卡片會保持勾選並顯示原因 |
| 在對話串留言 | 任務有 agent 且不在 `BACKLOG` / `CANCELED` → 移到 `TODO`，agent 讀到留言後繼續；若正在執行中，結束後自動重跑 |
| 留言以 `@slug` 開頭 | 先把任務轉給該 agent（正在執行的會被停止），再照上一列處理 |
| 按「Stop」或把執行中的卡片拖走 | 取消該次執行的 context，LLM 呼叫中止，任務停在 `WAITING_HUMAN` 或你拖到的欄位 |
| 改派給別的 agent | 正在執行的會被停止 |
| 審核草稿 | Agent 產生的草稿與一般草稿一樣，在 Deliverables 頁核准後才會交給發布器 |

## 9. 排程

- 人在 Schedules 頁建立，或由具備 planning 能力的 agent 透過 `schedule_task` 建立（標記 `created_by: agent`，UI 會顯示「由 agent 建立」）。
- 每次觸發建立一個新任務：標題加上日期、帶 `scheduled` 標籤、指派給設定的 agent，並立即喚醒 runner。
- 驗證：合法的 5 欄位 cron 或 `@daily` 等描述子；連續觸發間隔必須 ≥ 5 分鐘（用接下來 5 次觸發時間檢查），避免 agent 建出每分鐘跑一次的排程。驗證失敗時，錯誤會回給 agent，讓它自行修正。
- `Run now` 可以立即產生一次任務。

### 發布預設值

排程（或任務）可以指定發布器和帳號（`publisher_connector_id`、`publish_accounts`）。排程開出的任務會帶上，
子任務從上層繼承，agent 為這類任務寫的草稿會自動選好這個發布器，以及和草稿平台相符的帳號。有勾帳號時，任務說明會告訴 agent
這些帳號涵蓋哪些平台，`create_post_draft` 也會拒絕其他平台的草稿（例如只勾 Threads 帳號就不能寫 Instagram 草稿）。草稿仍然要經過人工審核，
預設值只是省去每次手動選擇。

## 10. 防護與上限

| 項目 | 上限／行為 | 位置 |
|---|---|---|
| 每次執行回合數 | 角色設定 `max_turns`（預設 12，Chief 16，最高 40） | `store/agents.go` |
| run 的 context 可以多滿 | 預設為模型上限的 80%（`CUEFLOW_CONTEXT_HANDOFF`）；超過時 run 會寫交接筆記並等人處理（§6.3），寫筆記最多可以超過回合上限 2 輪。任務頁會把每個 run 最新一次的 prompt 顯示成「Context 182K / 1M (18%)」，達到這個比例起變色，不知道模型上限時則不顯示百分比 | `config`、`crew/handoff.go` |
| 下一次 brief 帶入的交接筆記 | 12,000 字（其餘在 `handoff.md`） | `crew/handoff.go` |
| 連續自動交接次數（開啟 Auto hand-off 時） | 3 次；下一次會等人處理。有交接停下等人、有 run 以其他方式結束（Auto-recover 的 `retry` 除外），或有人留言，計數就重新開始 | `crew/handoff.go` |
| 連續自動恢復次數（開啟 Auto-recover 時） | agent 的 `auto_recover`，最多 10；退避 30 秒起加倍，最長 10 分鐘；下一次失敗會等人處理。其他任何結果、有人留言，或有人改變狀態或按 Run，計數就重新開始 | `crew/recover.go` |
| 每次執行建立的子任務 + 獨立任務 | 8 | `crew/tools.go` |
| 每次執行建立的草稿 | 10 | `crew/tools.go` |
| 委派深度 | 3 層 | `crew/tools.go` |
| 餵回模型的單一工具結果 | 回傳外部內容的工具（MCP 工具，含經人核准的呼叫；`read_url`；`search_materials`），其超過 8,000 字（`saveResultOver`）的文字結果會完整存成任務檔案 `results/<工具>-<n>.txt`（第一行是工具與參數；不會覆蓋既有檔案），模型收到檔名、總長度和前 2,000 字，以及接著讀的位置。回報 CueFlow 自身狀態的工具（任務、agent、記憶、子任務結果、檔案）照舊直接放進對話；錯誤、非文字結果、超過 8 MB 的結果，以及存檔失敗的結果也一樣。直接放進對話的結果超過 32,000 字會截斷並附註截掉多少（顯示在對話串時為 2,000 字） | `crew/files.go`、`crew/tools.go` |
| 一次 run 的對話歷史 | 所有 connector 都只往後加：已送給模型的內容不會被截斷或改寫（Claude 的 thinking block 綁定這些內容），除了模型本身的 context 上限外沒有其他限制。Claude connector 會快取它（Prompt caching，預設開啟；端點不接受 `cache_control` 時，connector 會不帶它重試並記一筆警告）；其他 connector 每輪都重送完整歷史，除非 provider 自己有快取。run 超過 context 上限時會停下並說明原因；回覆後會從任務和對話串重新開始一個新的 run | `crew/crew.go`、`connectors/anthropic` |
| 任務簡報帶入的對話 | 最近 60 則 | `crew/prompt.go` |
| 任務簡報列出的檔案 | 最多 30 個（名稱、大小、屬於哪個任務、第一行開頭；不含內容；自己與上層的在前，直屬子任務的在最後），其餘只顯示數量；`list_files` 最多列出 100 個 | `crew/files.go` |
| 單次 `read_file` | 30,000 字 | `crew/files.go` |
| 單一任務檔案 | 8 MB | `store/task_files.go` |
| 帶入的記憶 | 最近 30 筆，單筆 2,000 字 | `crew/crew.go`、`store/agents.go` |
| 排程頻率 | ≥ 5 分鐘 | `scheduler.ValidateSchedule` |
| 並行任務 | 每個 org 3 個，跨所有 instance 合計（org 的 `agent_concurrency`，1–64，在「Manage orgs」設定；未設定時用 `CUEFLOW_AGENT_CONCURRENCY`）。external（self-driven）agent 的任務不計入 | `store.ClaimTodo`、`config` |
| 單次模型呼叫 | 10 分鐘；所有 LLM connector 都以串流接收回覆，長回覆不會被其他 connector 請求適用的逾時（`CUEFLOW_CONNECTOR_HTTP_TIMEOUT`，預設 90s）切斷，也不會被 proxy 的閒置逾時切斷。Claude connector 最多等 2 分鐘開始回應，串流中斷或回報過載時會重試；不支援串流的 OpenAI 相容伺服器照舊一次讀取，同樣以 10 分鐘為限 | `llm/llm.go`、`connectors/anthropic`、`connectors/openai` |
| 執行租約 | 2 分鐘，每 40 秒續約；過期 → `WAITING_HUMAN`。每次認領都會產生負責該次的執行 id（`tasks.run_id`），執行只在自己那次認領下續約、結束任務：若某次執行卡住超過租約、任務又被重新認領，它會在下一次呼叫工具或心跳時停下（看哪個先到；該次工具呼叫在執行前就被拒絕），把任務留給新的執行 | `crew/crew.go`、`store.Claim` |
| `read_url` | 只允許 http(s)；連線時擋 loopback / 私有 / link-local / CGNAT / multicast；最多 5 次重新導向；2 MB、30 秒（超過 2 MB 的網頁在此截斷，結果以 `truncated` 註明）；回傳網頁全文，長的會存成任務檔案（見上）；不走系統 proxy（`CUEFLOW_AGENT_ALLOW_PRIVATE_URLS=true` 可放寬） | `crew/fetch.go` |
| 發布 | 任何 agent 都做不到，見 §4 | `guard`、`connector` |

## 11. 提示詞設計

System prompt 由程式組合，順序固定：

1. **身分與工作守則**：你是誰、正在處理任務 #N、自主推進、必要時才問人、不能發文、事實必須有來源、長任務要回報進度、結束時用 `complete_task` 總結、用指定語言溝通。
2. **委派守則與隊友名單**（有 delegation 能力時）：每位隊友的 slug、角色、描述與能力，引導「交給專家，但不要為瑣事開子任務」，完成前要檢查子任務成果。
3. **排程守則**（有 planning 能力時）：週期性需求用排程而不是只做一次，並推斷合適的時區。
4. **角色 instructions**：使用者在 UI 編輯的人設與長期指示。
5. **記憶**、**目前時間**。

角色之間的差異全部來自「能力（決定看得到哪些工具）」加上「instructions（決定怎麼做）」，因此新增一個角色（例如「數據分析師」或「客服回覆員」）不需要改程式。

## 11a. 外部 agent（ACP runtime）

agent 可以把執行工作交給外部的 coding agent，取代 CueFlow 內建的 LLM 迴圈。agent 的 **Runtime** 指向一個「External agent (ACP)」connector（型別 `acp_agent`、類型 `runtime`），裡面描述怎麼啟動它：預設有 Claude Code（`claude-agent-acp`）、Codex（`codex-acp`）、Gemini CLI（`gemini --acp`）、OpenCode（`opencode acp`）、Goose（`goose acp`），也可以自訂指令。憑證（API key、`claude setup-token` 產生的 Claude Code OAuth token）加密存在 connector，以環境變數傳給 agent。

```mermaid
sequenceDiagram
    participant C as Crew runner
    participant A as 外部 agent（ACP，stdio）
    participant M as CueFlow MCP 端點（/mcp/run/{token}）
    C->>C: 註冊只屬於這個任務與 agent 的一次性 MCP 端點
    C->>A: 在空的暫存目錄啟動（獨立 process group）
    C->>A: initialize（不提供 client 檔案系統與終端機）
    C->>A: session/new {cwd, mcpServers: [cueflow → HTTP，或透過 `cueflow mcp-bridge` 走 stdio]}
    C->>A: session/prompt（運作規則 + agent 提示詞 + 任務簡報）
    A-->>C: session/update（訊息片段、工具呼叫）→ 寫進任務對話串
    A->>C: session/request_permission → 允許 CueFlow 工具、think、網頁擷取；其餘拒絕
    A->>M: tools/call create_post_draft、add_comment、complete_task…
    M->>M: 與內建迴圈相同的工具程式與檢查
    C->>A: 執行過終止型工具後（或逾時、按 Stop）送出 session/cancel
    C->>C: 註銷端點、結束 process group、刪除暫存目錄
```

- **同樣的工具、同樣的保證**：MCP 端點只提供該 agent 能力範圍內的工具，由和內建迴圈相同的程式執行（寫入對話串、各種上限、草稿進審核），依然沒有任何發布工具。
- **權限政策**：允許 CueFlow 的 MCP 工具、`think`，以及（可設定）`fetch`；`execute`、`edit`、`read`、`delete`、`move`、`search` 與其他類型一律拒絕，並記在對話串。client 也不宣告檔案系統與終端機能力。
- **無狀態執行**：每次執行都是全新的 ACP session，用任務簡報重建上下文，和內建迴圈相同，不需要管理 session ID。
- **結果對應**：有呼叫終止型工具就以它為準；否則 `end_turn` → 完成（以 agent 最後一則訊息為結果），`max_turn_requests`／`max_tokens` → 回合用盡，`refusal` → 失敗，逾時 → 失敗。
- **Token 用量**：agent 在 prompt 結果中回報時才會記錄。

## 11b. 外部工具（MCP server）

操作者可以新增 **MCP server** connector（類型 `tools`，支援 Streamable HTTP、SSE、stdio），並指定給 agent 使用
（`tool_connector_ids`）。它的工具會以 `<server>__<tool>` 的名稱出現在這些 agent 的工具清單裡，內建 loop 與 ACP runtime 都適用。

每個工具在 connector 頁面設定權限：

| 權限 | 效果 |
|---|---|
| `allow` | agent 直接呼叫 |
| `ask` | 呼叫會先記錄（`tool_approvals`），在任務對話顯示核准卡片，本次執行結束、任務停在 `WAITING_HUMAN`。按 **Approve & run** 由伺服器端執行並把結果寫回對話；按 **Reject** 寫回拒絕（可附說明）。沒有待核准的呼叫後，任務回到 `TODO`，agent 帶著結果繼續 |
| `deny` | agent 看不到這個工具 |

沒有設定過的工具用預設值：server 標示唯讀（或名稱像查詢：get、list、search…）就是 `allow`，其他是 `ask`。
看起來會發文、傳訊息、刪資料或動到金流的工具會標成 *risky*，要改成允許時會再確認一次。server 之後新增的工具也套用預設值，
所以除非是唯讀，新工具不會在沒人看的情況下執行。權限由操作者自行決定：允許的工具會在 CueFlow 審核流程之外執行。

### 工具名稱與前綴

tool server 的工具名稱是 `<前綴>__<工具>`。前綴取自 server 名稱：轉小寫，把連續的 `a-z 0-9 _ -` 以外的字元換成 `_`，去掉頭尾的 `_`，
再截到 20 個字元（什麼都不剩就用 `mcp`）：名為 `Notes` 的 server 產生 `notes__search`。整個工具名稱最長 60 個字元。

兩個 tool server 不能有相同的前綴，因為同一個 agent 可能同時被授權使用兩者。新增或改名時，若名稱的前綴和另一個 tool server
（任何 agent、啟用與否）相同，會被拒絕並回 `400 invalid_argument`：

```text
tool server "Notes" already gives its tools the name prefix "notes__" (from the first 20 characters of its name); choose a name that does not reduce to "notes"
```

名稱**留空**時會自動填入（stdio 為 `MCP · <指令>`，HTTP 為 `MCP · <主機>`）。若該前綴已被使用，預設名稱會編號：
`MCP 2 · <主機>`、`MCP 3 · <主機>`……名稱以儲存時（截到 64 個字元）的樣子檢查。

CueFlow 自己的工具在 Claude Code 會標記為一開始就載入，connector 的工具則不會；見
[external-agents.md](external-agents.md#外部-agentacp)。

**升級注意。** 既有的 tool server 與它們的工具名稱不變，也沒有 migration。已經共用前綴的兩個 server 照常運作，不改名的編輯也照常；
但對其中一個改名，或新增會衝突的 server，現在會回上面的 `400`：請改成前 20 個字元（經過上述替換後）不同的名稱。
兩個會衝突的 server 在同一瞬間建立時，仍可能都成功；請改掉其中一個的名稱。

## 12. 端到端範例

使用者在 Command 輸入：「每天早上 8 點整理 AI 新聞並寫成 Threads 草稿」。

1. 建立任務 #1，指派 Chief，狀態 `TODO`。
2. **Chief Run 1**：判斷這是週期性需求，但時間點不明確時會 `ask_human`；這裡已經說了 8 點，所以直接 `schedule_task`（`0 8 * * *`、`Asia/Taipei`，指派 Writer，描述寫清楚要蒐集前一天的 AI 新聞並寫草稿），再用 `remember` 記住「使用者偏好每天 8 點收 AI 新聞草稿」，最後 `complete_task` 回報設定了什麼。#1 → `REVIEW`。
3. 隔天 08:00：排程建立任務 #2「整理 AI 新聞寫成 Threads 草稿 · 2026-10-05」，指派 Writer，自動開始。
4. **Writer Run**：`fetch_sources` → `search_materials` → 需要時 `web_search` / `read_url` 查證 → `create_post_draft`（Threads，超過 500 字會自動拆成串文）→ `complete_task` 回報草稿 ID。#2 → `REVIEW`。
5. 你在 Deliverables 頁看到草稿，修改後核准 → deliverables worker 交給發布器發出。
6. 想調整風格時，直接在 #2 留言「語氣再犀利一點，結尾加問題」，Writer 會重跑並用 `revise_draft` 修改尚未核准的草稿；或者用 `@editor 幫我檢查` 把任務轉給 Editor。

## 13. 已知限制與後續方向

- **成本控管**：目前以回合與數量上限控管，尚未有以 token 或金額計算的預算上限；`agent_runs` 已記錄 token 用量，可作為後續做每日預算的基礎。
- **長任務壓縮**：上下文採「最近 60 則」截斷，非常長的任務可能遺失早期細節；可以改成由 agent 自己寫階段摘要。
- **結構化產出**：子任務結果目前是自由文字；要做資料管線時可加上 JSON schema 輸出。
- **外部 MCP 工具**：`internal/mcpx` 已提供工具分類（擋掉具副作用的工具），之後可以讓 agent 使用唯讀的第三方 MCP 工具。
- **單實例**：cron 不適合多實例部署（見 architecture.md §8）。
