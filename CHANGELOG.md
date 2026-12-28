# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).
Every pull request with a user-visible change adds an entry under
**[Unreleased]**; a release moves those entries under its version.

## [Unreleased]

## [1.0.2] - 2026-12-28

### Fixed

- Outgoing attachments no longer fail with Telegram's `MEDIA_FILE_INVALID`,
  which rejected Markdown (`.md`) files sent as `text/markdown`. The outgoing
  MIME type is now stripped of parameters (for example
  `text/markdown; charset=utf-8`), `MEDIA_FILE_INVALID` triggers the plain
  document retry, and the retry sends a generic binary document
  (`application/octet-stream`) for both single attachments and albums.

## [1.0.1] - 2026-12-22

### Fixed

- `GetPollVoters` now resolves voter display names from `res.Users` and
  `res.Chats` returned by `messages.getPollVotes` (and warms the peer cache)
  before falling back to cached peers or raw `u<id>` identifiers.

## [1.0.0] - 2026-12-22

### Added

- Call log events (`MessageActionPhoneCall` emitted as `call.event`) and
  read-only Telegram stories via `stories.getAllStories` (`ListStatuses`).
- Groups, invite links, moderation, forum topic CRUD, channel post comments,
  interactive messages, contact blocking, own profile edit, scheduled/silent
  send support, and interactive auth steps (`SubmitAuthStep`).
- Rich text entities and Markdown-to-entity sending, native albums
  (`MessagesSendMultiMedia` / `GroupedID`), TTL/spoiler metadata, rich media
  metadata (dimensions, duration, normalized waveform, voice/sticker/GIF), and
  outgoing location/contact sharing.
- Chat organization: archive (`folders.editPeerFolders`), pin, mute, mark
  unread, delete/clear history, disappearing TTL, Telegram folders
  (`DialogFilters` with a JSON filter) and cached group/channel avatars emitted
  on contact sync.
- Messaging parity: native `ForwardMessage`, `SendChatAction` (typing), cloud
  drafts (`SaveDraft`/`ClearDraft`), outbox read receipts, live pin updates,
  incoming typing/presence events, custom emoji reactions and cached user
  avatars. Events carry the `account_id` of the account.
- `SendPoll` (inputMediaPoll via messages.sendMedia, quiz answers, explanation
  and close timer), `ClosePoll` (editMessage), `GetPollVoters`
  (messages.getPollVotes) and a persistent `PollID → Poll` cache. Votes use the
  raw option bytes (`ans.Option`) and poll updates that omit `u.Poll` are
  completed from the cache. Declare the `poll_create` capability.

### Changed

- Updated `github.com/cestila/ConduitOmniChat/sdk` to `v1.0.0`.

### Fixed

- Store cached Telegram avatars under
  `~/.local/share/conduit/media/avatars/telegram` so Tauri's `local-media://`
  allowlist can serve them.
- `DeleteMessage` uses `channels.deleteMessages` for channels, supergroups and
  forums instead of always `messages.deleteMessages`, so deleting still works
  there.
- `ClickButton` on quick reply keyboard buttons sends the button text as a
  message instead of asking for a callback answer.
- History sync registers the users and chats that come with the messages, and
  unread dialogs from different chats no longer collide on message ids.
- Updates go through `updates.Manager` (recovering `UpdatesTooLong` gaps) and
  the client reconnects with backoff after transient errors while permanent
  session errors stop immediately.

## [0.1.6] - 2026-12-02

### Fixed

- Dialog sync now lists both archive folders (0, 1 and 2) as well as the main one. Chats the user keeps archived were
  never registered as peers, so marking them read or sending to them failed with
  "chat de Telegram desconocido" on every attempt, and the retry after a failed
  lookup listed the same folder again.

### Added

- `GetGroupInfo`: report a group's title, about, members with their role
  (owner/admin/member) and the caller's own role, for the desktop group
  information panel. Covers supergroups (paginated, capped at 2000 members)
  and basic groups; departed members are excluded.
- Declare the `group_info` capability.
- `GroupAdmin`: add a member, remove one, promote or demote an admin and leave
  the group (a supergroup leaves through `channels.leaveChannel`, a basic group
  through `messages.deleteChatUser`), answering with the refreshed snapshot and
  reporting a provider refusal as a message instead of an error.
- `SearchDirectory`: wrap `contacts.search` with a bounded page and cache the
  users it finds, so an add-member picker can offer provider contacts and invite
  them by id.
- Declare the `group_admin` and `contact_directory` capabilities.


## [0.1.5] - 2026-11-27

### Added

- Continuous forum topic sync: topic pages are fully paginated (`messages.getForumTopics` with `offset_topic`/`offset_id`/`offset_date`, capped at 50 pages) and a complete list emits one `channel.reconcile` event per forum (`ServerId`, newline-separated live topic ids in `Body`, `SentAtUnix` = fetch start). An incomplete or failed list never emits it, because the core deletes what is missing irreversibly.
- Forum re-syncs on `updateChannel`, on pinned-topic updates and on `MessageActionTopicCreate`/`MessageActionTopicEdit`, coalesced per forum with a 3 s debounce and never running twice at once for the same forum, plus a 5 minute safety sweep of every known forum while connected.
- Deleted topics (`ForumTopicDeleted`, or absent from a complete list) forget their peer and are no longer synthesized, so catch-up stops fetching them; General is never forgotten.

### Fixed

- Forum topic titles are the real ones: the title comes from the topic itself, otherwise from the topic create/edit service message in the `messages.getForumTopics` response, otherwise from one bounded read of the topic's top message. A topic whose name is still unknown is never published as `Tema N` and no peer is registered for it, but it stays in the live `channel.reconcile` list so it is not deleted; as soon as the name is known the `channel.sync` is emitted with the real title and the existing conversation is renamed. Unchanged titles are not re-emitted on every sweep (only renames are).
- Forum supergroups: a message whose topic cannot be resolved is routed to the General topic (`_topic_1`) instead of a channel named after the group, and unregistered topics are no longer named after the group or with a made-up `Tema N`.
- The forum parent is no longer published as a `channel.sync` named after the group when topic sync fails or returns nothing; an empty topic list still publishes General.
- `messages.getDialogs` is now paginated (offset date/id/peer, capped at 50 pages), so forums beyond the first 100 dialogs get their topics.
- Messages in a topic whose name is still unknown are no longer published with an invented `Tema N` channel name nor register a peer with it: `ChannelName` stays empty until the real name is known.

## [0.1.4] - 2026-11-19

### Added

- Publish `plugin-metadata.json` as a GoReleaser release asset so `conduitd` can read plugin compatibility metadata directly from this repository's releases.

## [0.1.3] - 2026-11-19

### Added

- Implemented `SyncContacts` RPC to fetch contacts via MTProto when connected and return cached 1:1 human contacts (excluding bots, self, deleted users, groups, and channels), with unit tests.

## [0.1.2] - 2026-11-19

### Added

- `channel.disconnected` event emission when the MTProto client session terminates unexpectedly.
- Updated `github.com/cestila/ConduitOmniChat/sdk` to `v0.2.0`.

## [0.1.1] - 2026-11-13

First release with published binaries. Requires a `conduitd` that speaks
plugin protocol version 1 (SDK `v0.1.0`).

### Fixed

- The release workflow limits GoReleaser to two parallel builds: the v0.1.0
  build ran out of memory and published no binaries.
- `media.go` is formatted the same by the `gofmt` of Go 1.26 and Go 1.27, so
  CI passes.

## [0.1.0] - 2026-11-13 [YANKED]

Tagged, but the release build failed and no binaries were published. Use
0.1.1, which has the same features.

### Added

- Telegram user-account login by QR code over MTProto (gotd/td), with your own
  `api_id`/`api_hash` and optional cloud password (2FA).
- Text messages, media and voice notes, replies, reactions, polls, buttons,
  edit, delete, pin, read sync and forum topics.
- Plugin manifest (`GetManifest`) so the desktop app renders the account form
  and QR instructions.

[Unreleased]: https://github.com/cestila/conduit-plugin-telegram/compare/v1.0.1...HEAD
[1.0.1]: https://github.com/cestila/conduit-plugin-telegram/compare/v1.0.0...v1.0.1
[1.0.0]: https://github.com/cestila/conduit-plugin-telegram/compare/v0.1.6...v1.0.0
[0.1.6]: https://github.com/cestila/conduit-plugin-telegram/compare/v0.1.5...v0.1.6
[0.1.5]: https://github.com/cestila/conduit-plugin-telegram/compare/v0.1.4...v0.1.5
[0.1.4]: https://github.com/cestila/conduit-plugin-telegram/compare/v0.1.3...v0.1.4
[0.1.3]: https://github.com/cestila/conduit-plugin-telegram/compare/v0.1.2...v0.1.3
[0.1.2]: https://github.com/cestila/conduit-plugin-telegram/compare/v0.1.1...v0.1.2
[0.1.1]: https://github.com/cestila/conduit-plugin-telegram/compare/v0.1.0...v0.1.1
[0.1.0]: https://github.com/cestila/conduit-plugin-telegram/releases/tag/v0.1.0
