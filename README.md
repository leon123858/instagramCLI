# igcli — Official Instagram Graph API DM CLI for AI Agents

`igcli` 是一個基於 **Go 1.22 + Cobra + 純 Go SQLite (`modernc.org/sqlite`)** 開發的命令列工具，**100% 採用 Meta 官方合法 Instagram Graph API / Messaging API** 操作 IG 私訊信箱，專為「AI Agent 自動巡檢未讀粉絲來信、回應與寄信給指定粉絲」設計。

- **100% 官方合規、零封號風險**：不接觸 IG 密碼、不模擬手機私有協定。
- **純 Go 單一靜態執行檔**：免 `CGO` / `gcc`，內嵌 SQLite (`WAL` + `0600` + `secure_delete`) 維護本地已讀狀態與粉絲 `@username ↔ IGSID` 索引。
- **AI Agent 友善**：所有指令支援 `-o json`（或環境變數 `IGCLI_OUTPUT=json`），統一回傳 `{ "ok": true, "data": ... }` 與語意化 Exit Code。

---

## 1. 官方前置設定（取得 IG Access Token）

1. 將你的 Instagram 帳號免費切換為 **專業帳號（Creator 創作者 或 Business 商業帳號）**。
2. 在手機 IG App 進入 **「設定 → 訊息和限時動態回覆 → 訊息控制項 → 連結的工具」**，開啟 **「允許存取訊息 (Allow access to messages)」**。
3. 在 [Meta App Dashboard](https://developers.facebook.com/apps/) 使用 Business Portfolio 擁有的 App。從 **Use cases → Manage messaging & content on Instagram → Customize → API setup with Unified login** 設定 IG 帳號資產及 `instagram_basic` 和 `instagram_manage_messages` 權限。
4. 在 **Generate access tokens → Add account** 加入你的 IG 專業帳號。在 Instagram 網頁版的 **Apps and websites → Tester Invites** 接受邀請，再回到 App Dashboard 按 **Generate token**。[Meta Unified Login 入門文件](https://developers.facebook.com/documentation/instagram-platform/instagram-api-with-unified-login/get-started)

---

## 2. 編譯與測試

```bash
# 純靜態編譯單一執行檔
CGO_ENABLED=0 go build -o igcli ./cmd/igcli

# 執行完整本地 Mock 測試（無須真實 Token 與外部網路）
go test -race ./...
```

---

## 3. 四大核心指令用法

全域旗標：
- `-o, --output json`：輸出結構化 JSON（或設定 `export IGCLI_OUTPUT=json`）
- `-u, --account <username-or-id>`：多帳號時指定登入或操作的 IG 帳號
- `--db-path <path>`：自訂 SQLite 路徑（預設 `~/.local/share/igcli/igcli.db`，或透過 `IGCLI_HOME` 指定目錄）

### (1) 登入 / 狀態 / 登出 (`auth`)

CLI 使用 **Instagram API with Unified Login**。它用 Business Integration System User Access Token 透過 `graph.facebook.com` 查詢獲授權的 IG 專業帳號，並以該 IG 帳號 ID 操作私訊。這個流程不需要連結 Facebook 粉絲專頁。[Meta Unified Login 文件](https://developers.facebook.com/documentation/instagram-platform/instagram-api-with-unified-login)

登入會從旗標或 stdin 讀取 token，也會依序讀取已匯出的 `IGCLI_ACCESS_TOKEN` 和 `IG_TOKEN`。

```bash
# Unified Login，從環境變數讀取 token
./igcli auth login -o json

# 明確指定從 stdin 讀取 IG_TOKEN
printf '%s\n' "$IG_TOKEN" | ./igcli auth login --token-stdin -o json

# Token 授權了多個帳號時，指定 IG 帳號
./igcli auth login --account my_ig_username -o json

# 檢查登入狀態與 Token 有效性
./igcli auth status -o json

# 登出並清除本地 SQLite 中的 token 與對話狀態
./igcli auth logout -o json
```

若 token 過期或撤銷，請在 Meta 重新授權並產生 token，更新 `IG_TOKEN` 後再執行 `auth login`。如果已有同帳號的舊版 Instagram Login 資料，可用 `--db-path /path/to/unified.db` 在新資料庫登入，後續命令使用相同路徑。[Meta Token 管理說明](https://developers.facebook.com/documentation/instagram-platform/instagram-api-with-unified-login/authentication)

### (2) 列出近期或未讀對話 (`list` / `unread`)

底層先執行 `sync`（掃描最近 `-n` 筆對話，或 `--since-minutes X` 內有更新的所有對話並更新對話者資訊與 `is_read` 欄位），再從 SQLite 回傳清單：

```bash
# 同步最近 60 分鐘內有更新的對話，並只列出未讀粉絲來信
./igcli list --unread --since-minutes 60 -o json
# 快捷別名：
./igcli unread --since-minutes 60 -o json

# 同步最近 30 筆對話，列出前 10 筆（含已讀與未讀）
./igcli list -n 30 -l 10 -o json
```

### (3) 讀取特定粉絲對話訊息 (`read`)

先執行 `sync`，再由 SQLite `search` 解析出 `conversation_id`，向官方 API 讀取最近 `-m` 則訊息（官方上限 20 則）。若某則訊息為上次標記的 `last_seen_message_id`，回傳中會標記 `"is_last_seen": true`（文字模式標示 `<-- [LAST SEEN]`）：

```bash
./igcli read @fan_username -m 10 -o json
```

### (4) 標記對話已讀 (`mark` / `seen`)

由 SQLite `search` 查出粉絲 `IGSID` 與最新訊息 ID，向官方 API 發送 `sender_action: "mark_seen"` 並將 SQLite 標記為 `is_read = 1`（若已超過官方 24 小時互動視窗，遠端自動優雅降級，本地仍會標為已讀避免卡死）：

```bash
./igcli mark @fan_username -o json
```

### (5) 傳遞私訊給粉絲 (`send`)

直接查詢本地 SQLite DB 將 `@username` 轉換為 `IGSID` 後寄出（不重跑 `sync`），並自動把本地該對話更新為已讀：

```bash
# 先用 --dry-run 預覽解析出的 IGSID 與 24h 回覆視窗狀態（不實際寄出）
./igcli send @fan_username --text "嗨！謝謝你的來信" --dry-run -o json

# 使用 --text-stdin 安全寄出多行訊息（最適合 AI Agent）
./igcli send @fan_username --text-stdin -o json << 'EOF'
嗨！謝謝你的支持 😊
有任何問題歡迎隨時告訴我！
EOF

# 若距離粉絲來信已超過 24 小時（但在 7 天內，且 App 具備 HUMAN_AGENT 權限）
./igcli send @fan_username --text "不好意思晚回覆了！" --human-agent -o json

# 針對在貼文/Reels 留言的粉絲主動發送官方私訊回覆 (Private Reply)
./igcli send --comment-id 18029384756192837 --text "嗨！看到你的留言，私訊提供資訊給你～" -o json
```

> **官方 API 平台規則提醒**：Meta 官方 API 僅允許私訊曾與你互動過的粉絲（`IGSID` 標準回覆視窗為粉絲最後來信後 **24 小時**，`--human-agent` 為 **7 天**；貼文留言 `--comment-id` 私訊視窗為留言後 **7 天**），不支援對零互動陌生帳號冷啟動私訊。
