# 14: Classification and Standalone Question

**What to build:** An Admin defines Categories on an App. Each User question (and each follow-up) goes through one Classification call that picks a Category and writes a Standalone Question. Retrieval runs only on that Category's Knowledge Bases, using the Standalone Question. Follow-ups like "and for 2023?" work.

**Blocked by:** 06, 13

**Status:** ready-for-agent

- [ ] Admin can define Categories (name, description, one or more of the App's Knowledge Bases) and choose a separate chat Model for Classification
- [ ] Classification runs when the App has Categories or the Conversation has history; one call returns the Category and the Standalone Question; Apps with no Categories and no history skip it
- [ ] The Standalone Question is what gets embedded; the chat Model still receives the User's original question
- [ ] An unknown Category in the output is treated as "no Category"; the App's configured behaviour applies (search all Knowledge Bases, or reply with a fixed text)
- [ ] If the Classification Model lacks structured output, JSON mode with validation and one retry is used; if parsing still fails, the no-Category behaviour applies and the failure is logged
- [ ] The current date is passed to Classification
- [ ] Preview and logs show the Category, the raw question and the Standalone Question
