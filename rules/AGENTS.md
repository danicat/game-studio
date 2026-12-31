# Game Studio Agent Rules

This workspace uses the **Game Studio** plugin (`game-studio`) for Go and Ebitengine 2D game development, WebAssembly playtesting, and Sprite Studio animation workflows.

1. **Pass the active workspace path to `open_playtest`**: Whenever opening Game Studio via `open_playtest`, pass this conversation's exact active workspace or linked Git worktree directory as `workspace` so the side panel opens directly on that folder. Never guess another repository path.
2. **Keep credentials out of chat**: Never ask the user to paste raw API keys or tokens into chat. Direct App AI setup or credential changes to Game Studio's **Configure App AI** screen (reachable via Settings `⌘,` or when triggering an App AI feature) or the `node bin/launch.mjs setup auth` CLI.
3. **Fail fast with zero fallbacks**: Never substitute procedural placeholders or mock assets when an App AI generation tool reports missing authentication; report the exact error and direct the user to **Configure App AI**.
4. **Choose the right Playtest pacing mode (headless vs. human-copilot)**:
   - Use **headless fast mode** (`playtest_session` with `action: "start"`, `mode: "headless"`, `pacingMode: "headless"`) for autonomous regression runs, frame-by-frame verification, and automated capture when the user did not ask to watch live.
   - Use **human-copilot side-panel mode** (`open_playtest` followed by `playtest_session` with `mode: "copilot"`, `pacingMode: "copilot"`, `pace: 1.0` or `0.5`) whenever the user asks to watch the agent playtest live, so every input renders at a human-watchable pace in the side panel.
   - Use **named branching snapshots** (`playtest_snapshot` with `save`, `list`, `restore`, `delete`) to bookmark tricky moments and test alternate gameplay branches repeatedly from the exact same frame before capturing screenshots (`playtest_capture`) or exporting DVR MP4 clips (`playtest_dvr`).
