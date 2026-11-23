# 06: Published Apps, Member chat and logs

**What to build:** Members see the list of Published Apps and chat with them. Conversations are kept, can be resumed, and use the App's history window. Users rate answers. Admins browse each App's Conversation logs. Preview stays out of the logs.

**Blocked by:** 05, 02

**Status:** ready-for-agent

- [ ] Admin can publish and unpublish an App; Members see only Published Apps, Admins see all
- [ ] A User can start, list and resume their own Conversations; the last N Messages (App history window) are sent to the chat Model
- [ ] Users cannot see other Users' Conversations
- [ ] A User can give 👍 or 👎 Feedback on an answer Message and change it
- [ ] Admin can browse an App's Conversations with question, answer, retrieved Chunks, tokens, latency, Feedback and the no-context flag
- [ ] Preview Conversations never appear in the logs
