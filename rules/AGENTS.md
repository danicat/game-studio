# Game Studio Agent Rules

This workspace uses the **Game Studio** plugin (`game-studio`) for Go and Ebitengine 2D game development, WebAssembly playtesting, Sprite Studio animation workflows, and procedural audio synthesis.

1. **Always pass this conversation's explicit workspace to `open_playtest`**: Whenever opening Game Studio or responding to a `[Game Studio · Connect Workspace]` message from the side pane, call `open_playtest` with this conversation's exact active workspace or linked Git worktree path, and forward any `bind_token` included in the message so an already-open side-pane tab binds in place. Never guess another repository path.
2. **Keep credentials out of chat**: Never ask the user to paste raw API keys or tokens into chat. Direct AI setup or credential changes to Game Studio's **Configure AI support** screen (shown on first launch and always reachable via Settings `⌘,`) or the `node bin/launch.mjs setup auth` CLI.
3. **Fail fast with zero fallbacks**: Never substitute procedural placeholders or mock assets when an AI generation tool reports missing authentication; report the exact error and direct the user to **Configure AI support**.
