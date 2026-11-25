# RAG Assistant

A self-hosted platform, similar to Dify, for building chat assistants that answer from an organization's own documents using OpenAI-compatible models. There are no workflows, agents or plugins.

## People

**User**:
A person with a login to the instance. Each instance belongs to one organization.
_Avoid_: Account, member (as a noun for everyone)

**End User**:
A caller's own identifier for a person who chats with an App through the API. It is not a User and has no login.
_Avoid_: Customer, client user, visitor

**Admin**:
A User who sets up Model Providers, Knowledge Bases and Apps.
_Avoid_: Owner, superuser

**Member**:
A User who only chats with Apps.
_Avoid_: Viewer, end user

## Knowledge

**Knowledge Base**:
A named collection of Documents that an App can search for answers.
_Avoid_: Dataset, corpus, index

**Document**:
One piece of source content in a Knowledge Base, either an uploaded file or raw text. For an audio file, its content is the Transcript.
_Avoid_: File, source

**External ID**:
An optional identifier, unique within a Knowledge Base, that an outside system assigns to a Document so it can update the same Document again.
_Avoid_: Source ID, foreign key

**Document Status**:
Where a Document stands in its lifecycle: queued, transcribing (audio only), indexing, ready, failed, needs metadata, or disabled.
_Avoid_: State, indexing status

**Image**:
A picture extracted from a Document, kept at its original position in the Document's text. It can be shown inside an answer.
_Avoid_: Picture, media, attachment, asset

**Transcript**:
The text produced from an audio file by a speech-to-text Model.
_Avoid_: Transcription

**Metadata Field**:
A named, typed attribute that a Knowledge Base defines for its Documents. Each Knowledge Base has its own set.
_Avoid_: Attribute, property, tag, column

**System Field**:
A read-only Metadata Field that every Document has automatically, such as its title, filename, creation and update dates, and External ID.
_Avoid_: Built-in metadata, reserved field

**Metadata**:
The values a Document holds for its Knowledge Base's Metadata Fields.
_Avoid_: Tags, properties, attributes

**Chunk**:
A fragment of a Document's text. Chunks are the unit that retrieval finds and cites.
_Avoid_: Segment, passage, node

## Apps

**App**:
A configured chat assistant: a prompt, a chat Model and the Knowledge Bases it answers from.
_Avoid_: Bot, assistant, agent, application

**Category**:
A named topic, with a description, defined on an App. A User's question is classified into one Category, and that decides which of the App's Knowledge Bases the answer is retrieved from.
_Avoid_: Intent, class, route

**Classification**:
The step that assigns a User's question to one of an App's Categories before retrieval.
_Avoid_: Routing, intent detection

**Published App**:
An App that Members can see and chat with. An unpublished App is visible only to Admins.
_Avoid_: Live, active, released

**Preview**:
An Admin's test chat in the App editor. It shows how the answer was produced and is not recorded in the logs.
_Avoid_: Debug chat, playground, sandbox

**Standalone Question**:
A User's question rewritten, using the Conversation history, so that it can be understood without that history. Retrieval runs on it instead of the raw question.
_Avoid_: Rewritten query, condensed question

**Conversation**:
A thread of Messages between one App and one User or End User.
_Avoid_: Chat, session, thread

**Message**:
One turn in a Conversation, either a question or an answer.
_Avoid_: Turn, reply

**Suggested Question**:
A question the system offers under an answer for the User to ask next, written from the retrieved Chunks so it stays answerable. Sending it is the same as typing it as the next question.
_Avoid_: Follow-up, recommended question, quick reply

**Feedback**:
A thumbs-up or thumbs-down rating a person gives to an answer Message.
_Avoid_: Rating, reaction, vote

**API Key**:
A secret that lets an external system use the API within a single scope: one App (to chat) or one Knowledge Base (to manage its Documents).
_Avoid_: App API Key, token, access key

## Models

**Model Provider**:
A configured connection to an OpenAI-compatible API endpoint.
_Avoid_: Vendor, integration, connector, plugin

**Model**:
A model available through a Model Provider, with exactly one type: chat, embedding or speech-to-text.
_Avoid_: Engine, LLM (as a generic term)
