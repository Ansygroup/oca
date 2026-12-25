Supported Lite action domains:

Start a Lite session with `noca task session start <sandbox>` or reuse the current one. Run `noca sandbox tools <sandbox>` to see the allowed routes.

Direct service call format:
- `noca task send <sandbox> --service <service> --method <method> --path <path> [--json '<body>'] [--param key=value]...`
- The shorthand below describes operations. Use the HTTP method, path and request fields when calling `task send`. Put query parameters in `--param`.
- Browser requests use `body.session_id` from `/session/initiate`. The top-level `session_id` identifies the Lite session.
- Use the `state_id` of the screenshot for visual actions or the retained accessibility snapshot for actions using a `ref`.
- Check `status_code` and `body` for controller errors even if `task send` exits successfully.

Browser:
Controls the remote browser automation server. `index` refers to a browser element index from browser state/content introspection, `target_id` is a browser tab/session target, and `download_id` identifies a tracked download.
`init_session | navigate <url> | go_back | click <index> | input_text <index> <text> | scroll <x> <y> | scroll_to_text <text> | get_content | get_state | get_dropdown_options <index> | select_dropdown <index> <option_index> | create_new_tab [url] | switch_tab <target_id> | close_tab <target_id> | copy_element_text <index> | paste_text <index> | get_clipboard | clear_clipboard | get_download_status <download_id> | get_download_progress <download_id> | get_all_downloads | cleanup`

Direct browser calls:
- `POST /session/initiate` with `{"browser_args":["--enable-clipboard-read","--enable-clipboard-write"]}`
- `POST /navigation/go_to_url` with `{"session_id":"<session_id>","url":"https://example.com"}`
- `POST /interaction/click_element` with `{"session_id":"<session_id>","index":7}`
- `POST /interaction/input_text` with `{"session_id":"<session_id>","index":7,"text":"hello"}`
- `POST /state/get_current_state` with `{"session_id":"<session_id>"}`
- `POST /state/get_page_content` with `{"session_id":"<session_id>"}`
- `POST /session/cleanup` with `{"session_id":"<session_id>"}`

Computer:
`noca task view <sandbox>` returns a top-level `state_id`. With `task send`, use `body.data.state.header.state_id` from `/screenshot/` or a retained `/accessibility/snapshot`. Targets are `{"point":{"space":"capture_px","x":30,"y":14}}` (screenshot pixels; `desktop_px` for absolute desktop coordinates), `{"focused":true}` for keyboard input, or `{"ref":"<ref>"}` from an accessibility snapshot. Observe again after UI-changing actions.
`screenshot | screen | click <target> [button] [count] | move_to <point> | drag <from> <to> | scroll <target> <direction> <amount> | type <text> | key_press <key> | hotkey <key>... | key_down_up <key> <duration_ms> | actions <action>... | accessibility_snapshot | accessibility_action <ref> <action>`

Direct computer calls:
- `GET /screenshot/` (or `noca task view <sandbox>`) to capture the desktop and get `state_id`
- `POST /mouse/click` with `{"state_id":"<state_id>","target":{"point":{"space":"capture_px","x":120,"y":48}}}`
- `POST /mouse/scroll` with `{"state_id":"<state_id>","target":{"point":{"space":"capture_px","x":400,"y":300}},"direction":"down","amount":3}`
- `POST /keyboard/type` with `{"state_id":"<state_id>","target":{"focused":true},"text":"hello world"}`
- `POST /keyboard/keyPress` with `{"state_id":"<state_id>","target":{"focused":true},"key":"enter"}`
- `POST /keyboard/hotkey` with `{"state_id":"<state_id>","target":{"focused":true},"keys":["ctrl","c"]}`
- `POST /actions` with `{"state_id":"<state_id>","actions":[{"action":"click","target":{"point":{"space":"capture_px","x":30,"y":14}}}]}` for up to 20 actions in one lane
- `POST /accessibility/snapshot` with `{"scope":{"type":"active_window"},"view":"actionable","retain":true}` to get element `ref`s

Terminal:
For blocking commands, inspect `body.success` and `body.return_code`. For async commands, use `body.operation_id` for status and cancellation.
`run_command <shell_command> | run_command_async <shell_command> [timeout] | get_working_directory | set_working_directory <path> | read_file <path> | write_file <path> <content> | exists <path> | is_directory <path> | get_operation_status <operation_id> | get_active_operations | cancel_operation <operation_id> | health_check`

Direct terminal calls:
- `POST /command/execute` with `{"command":"ls -la","timeout":300}`
- `POST /command/execute-async` with `{"command":"npm install","timeout":300}`
- `GET /command/working-directory`
- `POST /command/working-directory` with `--param path=/tmp/project` to select an existing directory
- `POST /file/read` with `{"path":"config.json","encoding":"utf-8"}`
- `POST /file/write` with `{"path":"config.json","content":"...","encoding":"utf-8"}`
- `GET /operation/<operation_id>`
- `DELETE /operation/<operation_id>`

Recommended workflow:
- Capture a screenshot for visual input or a retained accessibility snapshot for a `ref`.
- Take the appropriate browser/computer/terminal action for the goal.
- Refresh the same type of observation after UI changes or `state_expired`.
- Refresh browser element indices with `POST /state/get_current_state` after navigating or changing the page.
