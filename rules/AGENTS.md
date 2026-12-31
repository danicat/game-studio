# Game Studio Agent Rules

This workspace uses the **Game Studio** plugin (`game-studio`) for Go and Ebitengine 2D game development, WebAssembly playtesting, and Sprite Studio animation workflows.

1. **Pass the active workspace path to `open_playtest`**: Whenever opening Game Studio via `open_playtest`, pass this conversation's exact active workspace or linked Git worktree directory as `workspace` so the side panel opens directly on that folder. Never guess another repository path.
2. **Keep credentials out of chat**: Never ask the user to paste raw API keys or tokens into chat. Direct App AI setup or credential changes to Game Studio's **Configure App AI** screen (reachable via Settings `⌘,` or when triggering an App AI feature) or the `node bin/launch.mjs setup auth` CLI.
3. **Fail fast with zero fallbacks**: Never substitute procedural placeholders or mock assets when an App AI generation tool reports missing authentication; report the exact error and direct the user to **Configure App AI**.
