# A fresh chat remembers a setting and says when its editor is unknown

Four fresh chats on macOS used the [published 0.99.64 plugin](https://github.com/confighubai/confighub-mini-plugin/releases/tag/v0.99.64). Each got one question: **what did we change here and why?**

| What the chat could see | Claude Code | Codex |
| --- | --- | --- |
| A Git-ignored `.env` change recorded by the plugin, plus a separate README edit visible in Git | Reported `PICKUP_WINDOW` changing from 14 to 37 because the depot ferry skips the noon crossing. Said the README editor and reason were unknown. | Reported the same values and reason. Said there was no record of who edited the README or why. |
| An uncommitted README edit, an empty settings record, and a named author on the initial commit | Reported the edit and said its author and reason were unknown. | Reported the same and distinguished its guess about the line’s purpose from a recorded reason. |

An earlier session made the setting change. The test runner made the later README edit outside that session. Each reader started with its own copy of the original record. The plugin hook logged the question in each chat. File hashes, Git status, the index and the commit were checked before and after each answer. All four left the app unchanged.

The four downloaded platform archives matched the build and the tagged marketplace by SHA-256. The macOS chats used the downloaded Apple Silicon binary with that marketplace’s hooks. [First answers and file checks](results.json)
