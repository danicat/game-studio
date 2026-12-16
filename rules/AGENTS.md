# Game Studio Agent Rules

This workspace uses the **Game Studio** plugin (`agy-game-studio`) for Go and Ebitengine 2D game development, WebAssembly playtesting, Sprite Studio animation workflows, and procedural audio synthesis.

1. **Always pass this conversation's explicit workspace to `open_playtest`**: Whenever opening Game Studio or responding to a `[Game Studio · Connect Workspace]` message from the side pane, call `open_playtest` with this conversation's exact active workspace or linked Git worktree path. Never guess another repository path.
2. **Layer 1 AI credentials (`skills/setup-ai/SKILL.md`)**: AI credentials for Nano Banana 3 (`image_generate`), Gemini Omni 1.2 Flash (`sprite_animate`), and Lyria (`music_generate`) live strictly in `${PLUGIN_DATA}/.env` (`~/.gemini/antigravity/plugin_data/agy-game-studio/.env`, mode `0600`) or explicit process environment variables, and are read-only inside the Game Studio UI. Whenever authentication is missing or the user asks to set up AI features for Game Studio, activate `skills/setup-ai/SKILL.md` and never ask the user to paste raw API keys into chat.
3. **Fail fast with zero fallbacks**: Never substitute procedural placeholders or mock assets when an AI generation tool reports missing authentication; report the exact error and guide the user through `setup-ai`.
