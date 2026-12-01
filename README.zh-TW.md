# Herdr Async Message Relay

[English](README.md) | **繁體中文**

為 [Herdr](https://herdr.dev) agent 提供持久化非同步訊息，以及可查閱歷史訊息的終端 UI。

**先入列，準備好再投遞，讓各角色持續工作。**

`hrelay` 將訊息寫入 SQLite 後便返回，不等待接收角色。獨立 worker 待該角色可接收時再投遞，某個角色忙碌不會阻塞其他角色。

## 功能

- **持久、非阻塞的訊息傳遞**：SQLite transaction commit 後才回覆成功，略過忙碌角色並維持同角色 FIFO。
- **穩定角色路由**：使用 `dev → gm`，而非暫時的 pane ID；尚未投遞的訊息會跟隨角色的新座位。
- **有界批次與安全重試**：預設每批最多三則、保留原文，提供冪等 key 與保守的不確定性復原。
- **本機傳輸**：私有 Unix socket 與 SQLite，不需要 TCP listener 或外部資料庫。
- **互動歷史介面**：透過 `hrelay ui` 查閱、篩選、檢視及刷新訊息，並在偏好設定選擇語言與主題。

## 訊息歷史 UI

**v0.5.0 已提供**。日常查閱歷史與完整本文，不必反覆執行查詢指令：

![hrelay ui：上方訊息歷史，下方詳細資料與完整本文](docs/assets/hrelay-ui.png)

*由實際執行中的 `hrelay ui` 終端擷取內容渲染成圖；訊息內容、本機路徑及內部識別資訊已遮蔽，保留原有布局與配色。*

- `Ctrl+F` 依發送方、接收方及狀態篩選。
- 列表、詳細資料、完整本文可獨立瀏覽，支援手動或每秒自動刷新。
- `Ctrl+P` 儲存**英文／繁體中文**及主題：Terminal、Catppuccin Latte、Dracula、Rosé Pine、Vesper。
- `?` 查快捷鍵；窄終端自動調整布局。主畫面按 `q` 離開，不會停止 worker。

在 Herdr pane 選定團隊根目錄；尚未啟動 relay 時，先執行一次啟動：

```sh
TEAM=/absolute/path/to/team
hrelay --root "$TEAM" server on
hrelay --root "$TEAM" ui
```

已設定 `DELIVER_ROOT` 的環境可在任何目錄直接執行 `hrelay ui`，詳見[團隊根目錄與實例](#團隊根目錄與實例)。UI 不會啟動或升級 worker，也不直接送信。配套新版 UI／worker（v0.10.0+）可顯示 core uncertain 批次造成的 queued 阻塞原因；選取 uncertain 項目按 **Ctrl+Enter**，查核重複投遞警告後按 **y**，將整批 uncertain 訊息重新排隊（Esc 取消）。明確確認的復原操作會寫入佇列，一般瀏覽不會。詳見 [復原操作及限制](docs/ui.md#queue-blocks-and-uncertain-retry)。**複製快捷鍵：**第一下 **y** 在畫面中央開啟按鍵提示方格；**yy** 複製完整原文、**yi** 訊息 ID、**yb** 批次 ID、**ys** 發送者、**yr** 收件者，Esc 取消。偵測到 OSC 52 能力則優先使用，否則以 pbcopy 備援；詳見 [能力判斷與寫入確認限制](docs/ui.md#y-copy-combinations)。**此處 Claude 攔截控制僅適用舊 Herdr，不適用 core。** **預設：**UI 預設每秒自動刷新，缺少 Claude 攔截政策時預設**關閉**，保留既有明確設定。v0.8.2 UI 已恢復 Ctrl+P 實驗性攔截開關與兩行淡化提示（v0.8.1 仍隱藏）；開啟選單不改政策，修改草稿後按 Enter 才儲存；`?` 分為瀏覧、篩選、設置、其他。已接線的 Hooks 在關閉攔截時仍持續記錄問答時間。現行路由與缺省政策需重啟為對應版本的 worker；發布或更新 CLI／UI 不會替換運行中的 worker。較早版本（例如 v0.6.0）缺少政策時預設開啟，升級保留既有明確開啟／關閉設定；**v0.8.2 觀測式攔截：**缺少或無法使用問答觀測時，不再額外擋通知；只有已觀測到配對身份的 PreToolUse、尚未收到該問題 PostToolUse 才擋。新增 `claude-run` 啟動包裝器記錄時間與世代，同 session 重啟後可排除舊 pending／遲到 Hook。v0.8.1 仍採原本嚴格 ready 規則。缺失事件可能漏攔，這是明確接受的 fail-open 取捨，不是完整防護。接線、舊政策遷移及限制見 [問答閘門文件](docs/claude-question-guard.md)。CLI 與 worker 都須相容 v0.5.0；更新插件不會替換已運行的 worker。

各版本變更、路由風險及升級注意事項見 [發布說明目錄](docs/releases/)。v0.6.0 加入依滑鼠位置分區捲動、左下淡色說明置底、欄位值強調，以及 `gg`／`G` 跳至已載入首尾資料。變更與升級注意事項見 [v0.6.0 發布說明](docs/releases/v0.6.0.md)，完整操作見 [UI 鍵位與偏好設定（英文）](docs/ui.md)。需要腳本、JSON 查詢、首次服務設定、CLI 語系旗標或復原時，再參閱 [CLI 操作與進階參考](docs/cli-reference.zh-TW.md)。

## v0.11.2：修復 resend 終端快照處理

v0.11.2 將儲存的 `tN@世代` 拆分，僅把 `tN` 傳給 hc；人工重送前核對唯一收件角色、root 與行程世代，取得結構化送出確認後才標 submitted。v0.11.1 僅放寬輸入格式檢查，仍可能把內部快照原樣傳給 hc 而發生 `not_found`。需更新 CLI 才能使用修復；安裝不會自行重送既有批次或重啟 worker，不需 Schema 遷移或重啟 worker。詳見 [v0.11.2 變更說明](docs/releases/v0.11.2.md)及 [人工重送檢查與限制](docs/core-backend.md)。

本版亦包含 [PR #26](https://github.com/avery20024/herdr-async-message-relay/pull/26)：UI 時間顯示採本機時區；啟動 UI 前可用 `HERDR_RELAY_TZ=Asia/Taipei` 或其他 IANA 時區覆寫，無效值則退回本機時區，不改動儲存的時間戳。

## v0.10.1：取消 queued 訊息

v0.10.1 新增**訊息取消**功能：`hrelay cancel --msg msg-ID` 可取消 queued 狀態的訊息，使其不再投遞。daemon 提供 `POST /v1/messages/{id}/cancel` 端點；只有 `queued` 訊息可取消，`dispatching`、`submitted` 及 `uncertain` 訊息不受影響。已取消的訊息保留於佇列紀錄中。全新安裝無需 schema 遷移；既有資料庫於首次啟動時自動升級。詳見 [v0.10.1 變更說明](docs/releases/v0.10.1.md)。

## v0.10.0：uncertain 重試 UI、複製快捷鍵與 core 修復

v0.10.0 新增 core **uncertain 重試 UI**：`status` 回傳 `queue_blocks` 阻塞原因與 `retry_supported`；在 TUI 選取 uncertain 批次後按 Ctrl+Enter → y 授權重試。另加 **y 複製快捷鍵**（yy／yi／yb／ys／yr），支援 OSC 52 或 pbcopy。同批修正三項 core 投遞 bug：前景行程不可用時的 ForegroundCWD 退回邏輯、貼入後 done→working 競態許可，以及 core 命令逾時預設提高為 30 秒。不需新 worker API 或 schema 遷移。詳見 [v0.10.0 變更說明](docs/releases/v0.10.0.md)。

## v0.9.0：herdr-core 後端

v0.9.0 新增 **hc 持久佇列後端**，介面依據 hc **0.1.21**。完整 `HC_TERMINAL_ID`／`HC_TERMINAL_SOCKET` 環境會自動選擇 core，也可明確設定 `HRELAY_BACKEND=core` 與絕對 `HC_SOCKET`。維持先入列，與舊 Herdr 的 state／服務隔離；標記不完整時拒絕，不跨通道退回。**v0.8.2 不支援 core**。CLI 與 worker 都需支援版本；發布或安裝不會切換 worker、搬移佇列或更新外部直接呼叫 hc 的腳本。

core 使用終端 name 而非 App 分頁標籤；結果 uncertain 不自動重送。core 不支援舊 Claude Hook 攔截；v0.9.0 TUI 仍顯示舊控制，可能誤顯示為 Off，不能據此視為有 core 防護。本版不含 herdr-app Mod。詳見 [v0.9.0 變更與升級注意事項](docs/releases/v0.9.0.md)及 [core 設定、路由與限制](docs/core-backend.md)。

## Installation

支援 **macOS／Linux 的 arm64、amd64**。舊插件後端需 **Herdr 0.9.3 以上**；core 模式依 **herdr-core（hc）0.1.21** 介面，不需要安裝舊 Herdr。core 可從 [Releases](https://github.com/avery20024/herdr-async-message-relay/releases) 下載平台套件、核對 `checksums.txt`，再依 [core 接線文件](docs/core-backend.md)設定。解壓套件不會安裝 App Mod 或啟動 relay。

舊後端在 Herdr 安裝插件：

```sh
herdr plugin install avery20024/herdr-async-message-relay
hrelay version
```

安裝器下載對應的預編譯執行檔，核對 checksum 與版本，並將穩定指令安裝至 `~/.local/bin/hrelay`。請在**啟動 agent 前**將該目錄加入 PATH，或使用安裝結果提供的絕對路徑；不需要 Go、Python 或 sqlite3 CLI。

### 舊 Herdr 插件安裝依賴

需要 Herdr、Git、`curl`、CA 憑證、`sh`、`tar`、`awk`、`mktemp`，以及 `sha256sum` 或 `shasum`。macOS 已提供一般 Unix 工具與 `shasum`；Debian／Ubuntu 可一次安裝下列套件。這些是安裝範例，不是插件自動執行的指令。

**macOS — 已安裝 [Homebrew](https://brew.sh)：**

```sh
brew install git curl herdr
```

**Linux — Debian／Ubuntu：**

```sh
sudo apt-get update && sudo apt-get install -y git curl ca-certificates tar gawk coreutils
curl -fsSL https://herdr.dev/install.sh | sh
```

其他發行版請安裝對應套件，並參照 [Herdr 官方安裝說明](https://herdr.dev/docs/install/)。受管理的背景服務另需 Linux 的 **systemd user session／DBus**，或 macOS 的 **GUI launchd domain**；無頭環境可採 [前景模式](docs/cli-reference.zh-TW.md#前景模式)。

**Windows — 以 WSL 準備 Linux 依賴，不代表原生 Windows 支援：**

此插件尚無原生 Windows 執行檔。若要準備 Linux 環境，請在系統管理員 PowerShell 執行：

```powershell
wsl --install -d Ubuntu
```

依提示重新啟動並完成 Ubuntu 首次帳號設定，再於 **Ubuntu 裡執行上述 Linux 指令**。Herdr、agents 與 relay 都須位於同一個 Linux 環境；原生 Windows Herdr 與 WSL session 不能視為同一個環境。這條 WSL 路徑尚未完成端到端驗證，詳見 [Microsoft WSL 說明](https://learn.microsoft.com/en-us/windows/wsl/install)。

### 其他安裝方式

- 固定版本或回退可用 `herdr plugin install avery20024/herdr-async-message-relay --ref <tag>`；一般安裝省略 `--ref`，後續更新沿用安裝時記錄的 ref。
- 從 [Releases](https://github.com/avery20024/herdr-async-message-relay/releases) 下載平台套件，核對 `checksums.txt` 後解壓，保留附帶授權與第三方聲明。
- 從 checkout 安裝、修復 PATH、升級行為與 checksum 信任邊界見 [安裝細節](docs/cli-reference.zh-TW.md#安裝細節)。

## 團隊根目錄與實例

Herdr 後端以一個團隊根目錄對應一個 relay 實例；v0.9.0 的 core 模式另綁後端／socket 並隔離 state 與服務登記，因此相同 root 可在兩種後端各有獨立實例。根目錄決定指令連到哪個佇列、socket 與背景服務，因此每個指令（包含 `hrelay ui`）都必須解析到與 worker 相同的根目錄。

告知 hrelay 根目錄有兩種方式：設定 `DELIVER_ROOT` 變數，或在根目錄放置 `.hrelay` 標記檔，讓其下任何目錄執行的指令由外層攔截到該根目錄。變數永遠優先於標記檔。

**根目錄的選擇順序**（先符合者優先）：

1. `--root PATH`（命令列顯式覆寫）
2. `DELIVER_ROOT`（變數，優先於標記檔）
3. 自當前目錄起向上最近、含有 `hrelay init` 所建立 `.hrelay` 標記檔的目錄
4. 以上皆無則報錯；hrelay 不會單以當前目錄作為根目錄

**從根目錄到實例（Herdr 後端）：**根目錄會轉為絕對路徑並解開符號連結。狀態目錄為 `$XDG_STATE_HOME/herdr-deliver/<sha256(根目錄) 前 16 位十六進位>`（未設定時為 `~/.local/state`），內含佇列與 `deliver.sock`；可用 `DELIVER_STATE_DIR` 覆寫。受管理的 launchd／systemd 服務以根目錄與狀態目錄的雜湊識別。因此不同根目錄擁有各自獨立的佇列、socket 與服務，同一台機器可並行多個專案；而解析後指向同一目錄的不同路徑則共用同一個實例。若以不同根目錄（例如某個角色子目錄）存取同一專案，會連到另一個空的實例，角色探索也找不到座位。

core 則依 root、後端與 socket 建立獨立 `herdr-deliver/core-<hash>` state 與後端專屬 registry。不要讓舊 binary 指向 core state 或重用舊 DB，詳見 [後端隔離](docs/core-backend.md#isolation-and-compatibility--新舊隔離)。

**常見設定**

- AI 團隊：由啟動器在各座位環境設定 `DELIVER_ROOT` 與 `HERDR_RELAY_FROM`，座位可留在各自目錄，仍能連到團隊 relay。已設定 `DELIVER_ROOT` 時，`hrelay ui` 與 `hrelay send` 可在任何目錄執行。
- 個人專案：在專案根目錄執行一次 `hrelay init`，它會建立標記檔並印出環境變數的 `export` 範例；之後在該根目錄之下任何目錄執行 `hrelay server on`、`hrelay ui`、`hrelay send` 都不必再額外設定。
- 核對：`hrelay status` 會印出 `project_root`；發送前先確認它是預期的目錄。`hrelay ps` 列出本機所有實例，`hrelay stop|start|rm ID` 管理它們（見[實例管理](docs/cli-reference.zh-TW.md#以-id-管理實例)）。

`.hrelay` 標記檔只記錄格式版本、不記路徑，複製到他處不會指向原根目錄。只有同名的一般檔案有效，目錄與符號連結皆忽略，也不以目錄名稱推測根目錄。

## Agent 整合

**v0.9.0 發送身分驗證：**發送 CLI 在 Ensure／入列前，使用發送 CLI 自己的實體 `pwd`，交叉核對選定後端的前景目錄與席位綁定；core 使用 HC_TERMINAL_ID，不混入繼承的舊 Herdr pane／tab。`--from`、`HERDR_RELAY_FROM`、`HERDR_SEND_FROM` 都是待核對宣告，不會互相覆蓋；矛盾或共用目錄歧義時拒送。唯一目錄可不設 sender 提示；具名共用席需唯一 pane／tab，Worktree 可用經查證的席位綁定，不以 basename 猜角色。非選定 Herdr／core 席位環境保留已授權的顯式 `--from` 人工／離線發送。v0.8.2 尚無此檢查；錯誤或矛盾的啟動提示現在會拒送，屬相容性變更，不是身分認證，也不修復問答期間誤投。詳見[解析、相容與限制](docs/sender-identity.md)。

在各 agent 的啟動環境設定團隊根目錄與實際發送身分：

```sh
export DELIVER_ROOT=/absolute/path/to/team
export HERDR_RELAY_FROM=dev
hrelay send gm 'Task 123 已備妥，請查核證據。'
```

**Herdr 後端角色探索：**前景目錄解析符號連結後，必須是嚴格位於 relay root 內的既存目錄。定址依序採有效的**分頁名稱**、Herdr agent 名稱、實體前景目錄 basename；不退回 shell `cwd`、不要求固定語言目錄。worker 以 `tab_id` 關聯 `herdr agent list` 與 `herdr tab list`，只移除 Herdr 的 `[n] ` 顯示序號。拓樸缺漏／無效或完整地址重複時暫緩投遞。名稱以 Unicode 字母開頭，後續允許字母、組合符號、數字、底線或連字號，最多 64 UTF-8 bytes，精確比對、不做 Unicode 正規化。合法離線地址可先入列，不必為每個地址建立目錄。**分頁名稱路由須使用 v0.8.2 worker；v0.8.1 僅支援 agent 名稱／目錄路由。**更新 CLI 或文件不會替換運行中的 worker。詳見 [agent 文件](docs/agent-usage.md)、[skill](skills/hrelay/SKILL.md) 與 [CLI 參考](docs/cli-reference.zh-TW.md)。

**多席具名座位：**例如分頁 `dispatch-front-login` 與 `dispatch-back-sort` 可共用前景目錄但各自收信。每席 HERDR_RELAY_FROM 與收件地址使用完整名稱，不寄到共用角色類型；每分頁只放一席收信 AI。同一完整地址對應多席時，即使只有一席 idle 仍拒絕，不任選、不廣播。分頁／agent 名稱是路由身份，不是純裝飾；有效分頁名稱覆蓋 agent／目錄名稱，被覆蓋者不再是別名。舊 Herdr 沒有 tab_id 時保留 agent／目錄備援；有 tab_id 但查詢失敗或分頁在兩次快照間消失時，本輪保守不投遞，下輪再探索。

**入列成功不等於已讀。** `accepted: true` 代表已儲存，不是已投遞、已讀或已核准。保留 message ID／冪等 key，不要換新 key 盲目重送。Herdr 後端若提交結果無法觀測，worker 會在短暫退避後依 FIFO 重送同一批訊息，最多 `DELIVER_MAX_ATTEMPTS` 次，因此投遞語意為 **at-least-once**；信封保留每則 message ID 供接收端辨識重複，core 則在 uncertain 後保留同角色後續訊息，待獲授權操作者核對與 resolve，不自動重送。詳見 [復原與投遞語意](docs/cli-reference.zh-TW.md#復原與投遞語意)及 [core 不確定性處理](docs/core-backend.md)。

## UI 主題

目前提供五種內建主題：

| 主題 | 外觀 |
| --- | --- |
| **Terminal**（預設） | 依終端的淺色／深色背景調整。 |
| **Catppuccin Latte** | 淺色背景，搭配紫色重點色。 |
| **Dracula** | 深色背景，搭配紫色重點色。 |
| **Rosé Pine** | 柔和深色調，搭配玫瑰／淡紫色重點色。 |
| **Vesper** | 近黑背景，搭配暖桃色重點色。 |

按 `Ctrl+P`，用 `↑`／`↓` 選擇 **Theme／主題**，再以 `←`／`→` 切換，按 `Enter` 儲存套用，或按 `Esc` 取消。主題僅影響 UI，不會修改終端的全域配色設定。

以下預覽以同一份已遮蔽的擷取資料，由 v0.5.0 UI 渲染；訊息本文、本機路徑與內部識別資訊均保持遮蔽。深色預覽採用搭配主題的終端底色，實際畫布可能隨終端設定而不同。

### Catppuccin Latte

![Catppuccin Latte UI 主題：淺色背景與紫色重點色](docs/assets/hrelay-ui-catppuccin-latte.png)

### Dracula

![Dracula UI 主題：深色背景與紫色重點色](docs/assets/hrelay-ui-dracula.png)

### Vesper

![Vesper UI 主題：近黑背景與暖桃色重點色](docs/assets/hrelay-ui-vesper.png)

## 文件

- [UI 鍵位、主題、偏好設定及限制（英文）](docs/ui.md)
- [CLI 操作、查詢、服務、設定、復原及開發](docs/cli-reference.zh-TW.md)
- [Agent 設定與 SOP 整合（英文）](docs/agent-usage.md)
- [Claude 問答安全閘門](docs/claude-question-guard.md) — 缺省攔截關閉（v0.6.0 為開啟），Hooks 仍需明確接線；不保證排除所有競態

佇列歷史可能含完整訊息與敏感路徑，分享截圖或匯出前請先檢查遮蔽；安全邊界為本機 OS 帳號，詳見 [安全與隱私](docs/cli-reference.zh-TW.md#安全與隱私)。

## 授權

[MIT](LICENSE)。Release archive 附有 Go runtime 與連結依賴的 `THIRD_PARTY_NOTICES.txt`。
