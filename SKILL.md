---
name: igcli-agent-skill
description: >
  Use `igcli` to read unread Instagram fan DMs, inspect conversation history, mark threads as read,
  and reply or send direct messages to fans via Meta's official Instagram Graph API.
---

# `igcli` — AI Agent Operating Guide

Always pass `-o json` (or set `IGCLI_OUTPUT=json`) when calling `igcli`.
All responses follow a uniform JSON envelope:

```json
{ "ok": true, "data": { ... } }
{ "ok": false, "error": { "code": "WINDOW_EXPIRED", "message": "..." } }
```

## Exit Codes
- `0`: Success
- `2`: Authentication / Permission error (prompt the user to run `igcli auth login --token-stdin`)
- `3`: Target not found in SQLite, validation failure (>1000 chars), or outside Meta's 24h/7d reply window
- `4`: Rate limit or transient network error (retry with backoff)

## Standard AI Fan-Mail Workflow

1. **Verify login status**:
   ```bash
   igcli auth status -o json
   ```
2. **Sync and list unread fan conversations** (use `--since-minutes` to reliably catch all conversations updated within the polling interval without missing bursts):
   ```bash
   igcli list --unread --since-minutes 60 -o json
   ```
   Check `conversations[].reply_window.standard_24h_open` to confirm the 24-hour official reply window is open.
3. **Read full recent context of a fan conversation (`m` up to 20)**:
   ```bash
   igcli read @fan_username -m 15 -o json
   ```
   Look for the message with `"is_last_seen": true` — messages after it are newly arrived since you last marked the thread read.
4. **Reply or message a fan** (prefer `--text-stdin` to avoid shell-quoting issues; keep messages `<= 1000` characters; use `--dry-run` first when user confirmation is desired):
   ```bash
   igcli send @fan_username --text-stdin -o json << 'EOF'
   Thanks so much for reaching out!
   EOF
   ```
   *(Sending a message automatically updates the local conversation state to `is_read: true`; run `igcli mark @fan_username -o json` if you want to send an explicit read receipt without replying, or before/after handling.)*
5. **Mark a thread read without replying**:
   ```bash
   igcli mark @fan_username -o json
   ```
