1.88.0
----------
 * fix: persist distinct inbound messages that share the same text when they have different external ids

1.87.0
----------
 * feat: add Instagram DM flags to restrict AI/flows to user-initiated DMs and hand secondary actions to humans
 * feat: add WWC human support actions and ingress token

1.86.0
----------
 * feat: implement per-channel gate for WhatsApp conversation routing

1.85.0
----------
 * feat: add support for persisting WAC seller echoes

1.84.1
----------
 * feat: match national-format TPH DIDs

1.84.0
----------
 * feat: implement failure reason handling for template messages

1.83.0
----------
 * feat: add opt-in OAuth2 access token refresh for E2 channels (token_refresh_enabled)
 * feat: redact the Authorization header in E2 send logs

1.82.2
----------
 * fix: decode JSON escapes in message metadata strings for WWC catalog messages

1.82.1
----------
 * chore: update speckit to vtex-cx-engineering 1.2.0 and add vtex-cx-review

1.82.0
----------
 * feat: send WAC handover context to Nexus on control_passed

1.81.0
----------
 * feat: email channel support for messages with cc, handle in copy participants reply, and handle channel send message to in copy participants.

1.80.0
----------
 * feat: implement WAC thread ownership functionality
 * feat: accumulate WAC context for WhatsApp messages
 * feat: enhance WAC standby context handling
 * feat: add failed reason handling for WAC sends

1.79.0
----------
 * feat: implement WhatsApp coupon button functionality

1.78.0
----------
 * feat: authenticate WhatsApp Cloud webhook forwards to integrations with COURIER_WHATSAPP_CLOUD_WEBHOOKS_TOKEN, with bounded retry
 * fix: verify the Meta signature before forwarding WhatsApp Cloud webhooks to integrations or Flows
 * fix: stop echoing the expected signature and request body on invalid Facebook, Instagram and WhatsApp Cloud signatures
 * feat: reuse the plain mailto URN for inbound email replies whose In-Reply-To or References cite a Message-ID stored on that same legacy contact. Its purpose is to unification of contacts to avoid the reply create a new contact for email channel.s

1.77.0
----------
 * feat: implement WWC custom_data handling for outbound /send

1.76.0
----------
 * feat: add PSTN telephony channel handler (TPH)

1.75.0
----------
 * feat: implement WhatsApp sticker validation and handling
 * fix: Correction for sending XML and text files on WhatsApp

1.74.1
----------
 * feat: Enhanced the downloadMediaToS3 function to generate unique filenames for attachments, preventing collisions between files with the same extension.

1.74.0
----------
 * feat: presign attachment URLs in memory at send time
 * feat: add StripPresignParams to get a stable canonical media URL
 * fix: handle presigned and private media in WhatsApp handlers

1.73.1
----------
 * fix: stop channel lookups from waiting forever on concurrent cache misses

1.73.0
----------
 * refactor: enhance Teams handler with single-tenant token support
 * fix: stop gzipping responses that retained flate writers

1.72.1
----------
 * refactor: update Instagram comment handling and test cases

1.72.0
----------
 * feat: emit named WhatsApp Cloud API template parameters and refuse named templates on on-premises/360dialog

1.71.0
----------
 * refactor: improve Instagram comment handling and test cases

1.70.1
----------
 * enhance Instagram comment handling with reply configuration

1.70.0
----------
 * feat: add support for forwarding Instagram feed comments to agents

1.69.0
---------- 
 * feat: Refactor WAC webhook routing to support batched multi-entry payloads
 * feat: implement media URL encoding for WhatsApp and Facebook handlers
 * feat: enhance order metadata handling in webchat- #316

1.68.2
----------
 * fix: remove fallback to ResponseToExternalID for whatsapp context reply

1.68.1
----------
 * fix: whatsapp context reply strategy

1.68.0
----------
 * Add conversation orchestration support for WhatsApp Multi-Partner

1.67.0
----------
 * feat: add support for interactive carousel with WebP images in WhatsApp

1.66.1
----------
 * feat: add conversation starter metadata handling in weniwebchat

1.66.0
----------
 * feat: whatsapp context reply support

1.65.0
----------
 * feat: add configurable pprof HTTP server with auth support

1.64.0
----------
 * feat: implement CTWA referral source handling and testing
 * feat: add support for conversation_started events in Flows backend 

1.63.0
----------
 * feat: enhance CTWA event handling in backend

1.62.0
----------
 * feat: add GetContactFieldValue method to Backend interface and implement related functionality
 * feat: add ReplaceWhatsAppBSUIDOnContact method to manage WhatsApp BSUID URNs

1.61.0
----------
 * feat: Persist email thread metadata on outbound sends so subsequent replies reuse subject and extend References instead of starting a new thread
 * feat: Block inbound email by mailbox — blocking any virtual (+wt-) contact stops all future messages from that real address

1.60.1
----------
 * fix: publish whatsapp-cloud-token (WAMID return) for AB2/is_multi_agents projects so agent messages get external_id in chats-engine; keep billing create suppressed for AB2

1.60.0
----------
* feat: Enhance email channel thread, Each new email thread (by root Message-ID) creates a distinct Temba contact
* feat: Replies now resolve correctly even without an active flow session, via a fallback chain: response_to_external_id → response_to_id → last contact message with external_id.

1.59.1
----------
 * fix: Update WhatsApp message handling to improve URN assignment logic

1.59.0
----------
 * feat: Add support for 'request_contact_info' interaction type in WhatsApp message handling and update related tests
 * refactor: Refactor the parsing of the catalog message body and header to correctly handle backslashes

1.58.0
----------
 * feat: Implement user ID and parent BSUID update handling in WhatsApp messages

1.57.1
----------
 * fix: extract filename from URL path to avoid query params in media upload

1.57.0
----------
 * refactor: Update wacOrderDetails structure to make Order field optional and adjust order handling logic for improved flexibility
 * feat: Add button metadata processing for WhatsApp messages and update test cases to include button message handling

1.56.0
----------
 * refactor: Simplify order structure in WhatsApp message handling by removing redundant catalog_id field
 * feat: Add support for sending product carousel messages

1.55.0
----------
 * refactor: Update WhatsApp message handling to align with new template structure and improve marketing message detection

1.54.0
----------
 * feat: Add RFC 5322 threading headers support to email channel for inbound and outbound reply threading

1.53.1
----------
 * fix: Update gocommon dependency to version 1.17.0

1.53.0
----------
 * feat: Enhance WhatsApp message handling with support for BSUID and username, including new test cases for various message formats
 * feat: Add support for story replies in Instagram message handling with metadata integration

1.52.0
----------
 * feat: Add category and correct category fields to moTemplatesPayload
 * feat: Add DirectSendTemplateName

1.51.0
----------
 * feat: Add BroadcastID to TemplateMessage and related functions for improved message tracking

1.50.1
----------
 * feat: check if org is not ab2(is_multi_agents) before publish billing message event

1.50.0
----------
 * feat: Update contact handling to support name updates and truncation in backend tests

1.49.1
----------
 * feat: Add Extra field to product for wwc-socket messages

1.49.0
----------
 * feat: Add payment request templates for PIX, Boleto, and multiple payment options in WhatsApp handler
 * feat: Implement payment notification handling for WhatsApp Cloud API
 * feat: Add BroadcastID field to Msg interface and related implementations
 * feat: Add FlowToken field to FlowMessage and update related handling in message processing

1.48.0
----------
 * feat: Add DirectSend and TTLSeconds methods to Msg interface and implement in mockMsg and DBMsg types
 * fix: Enhance MultiBillingClient to route messages correctly based on RoutingKeyWAC

1.47.1
----------
 * feat: Add support for product URLs in WeniWebChat handler

1.47.0
----------
 * feat: Support for sending interactive carousel messages to WAC
 * feat: Enhance billing configuration and implement MultiBillingClient

1.46.1
----------
 * feat: add currency field to product items in WeniWebChat handler

1.46.0
----------
 * feat: Convert webp images to png for template messages

1.45.0
----------
 * feat: Add product message handling and testing for catalog interactions to weniwebchat

1.44.2
----------
 * refactor: Refactor the metadata handling of WAC, IG, and FBA to support adding metadata to root and overwrite message fields

1.44.1
----------
 * fix: Update order details handling to make catalog_id optional

1.44.0
----------
 * fix: Correct session limit error in product list

1.43.0
----------
 * feat: Add support for sending carousel templates on WhatsApp

1.42.0
----------
 * Feat: wwc handle new contact fields

1.41.1
----------
 * Implement metadata handling for WhatsApp Cloud API messages with overwrite support

1.41.0
----------
 * Add support for CTA Message on Weni Webchat

1.40.1
----------
 * Add mmlite debug logs

1.40.0
----------
 * Update MMLite event handler
 * Add support for handling WhatsApp reaction messages

1.39.2
----------
 * Fix handling contact name on whatsapp calls

1.39.1
----------
 * Add support for List Message on Weni Webchat

1.39.0
----------
 * Add support for WhatsApp One Click Payment

1.38.0
----------
 * whatsapp calls with phone number id and name on callData

1.38.0
----------
 * Handle whatsapp calls

1.37.0
----------
 * Separate product messages without limitation for WhatsApp

1.36.3
----------
 * Send TemplateUUID to billing create queue

1.36.2
----------
 * Ignore unsupported messages in the Cloud API

1.36.1
----------
 * External v2 support for send_url_template like a send_template

1.36.0
----------
 * Add external api v2 channel handler

1.35.0
----------
 * use MakeHTTPRequestWithRetry on weniwebchat handler to avoid request connection errors and other transitory errors

1.34.0
----------
 * Refactor billing message handling to simplify conditions and ensure status is included in billing messages

1.33.0
----------
 * Add typing action handling for Weni Webchat

1.32.1
----------
 * Add contact name field to billing Message struct

1.32.0
----------
 * Save data from click to whatsapp id

1.31.0
----------
 * Enhance WhatsApp message handling to support marketing templates

1.30.0
----------
 * Add status field to Message struct and update related functions

1.29.0
----------
 * Refactor model message sending logic to avoid unnecessary logging
 * Refactor metrics handling
 * Feat: s3 upload metric

1.28.0
----------
 * Implement template support in messaging system
 * Feat/wac demo

1.27.0
----------
 * Feat/prometheus
 * Enhance Instagram payload processing to ignore comments from the channel itself, preventing potential reply loops

1.26.0
----------
 * Add ActionSender interface and MsgActionType for message actions

1.25.0
----------
 * Adjust number management with the ninth digit for WhatsApp

1.24.0
----------
 * Feat: Save WAC context in Msg metadata
 * Feat: remove contact last seen write on sender

1.23.1
----------
 * Fix contact created with name as identity instead real name on WriteLastSeenOn

1.23.0
----------
 * Implement contact last seen feature

1.22.0
----------
 * add wenichats msg uuid that be sent to rmq exchange

1.21.0
----------
 * Add support for Instagram replies: comments, by tag and private reply

1.20.1
----------
 * Fix version

1.20.0
----------
 * Prevent contact duplication by check whatsapp variation before create

1.19.4
----------
 * Change product field name

1.19.3
----------
 * Fix webhook panic on value assertion failure

1.19.2
----------
 * Fix webhook panic on parse nil to string for get method request value

1.19.1
----------
 * Billing send message to exchange with routing keys instead directly to queue

1.19.0
----------
 * Feat: Add buttons support to whatsapp template message
 * Feat: Order details template

1.18.5
----------
 * Fix: document name on template message for whatsapp cloud

1.18.4
----------
 * Fix: Handle error for Whatsapp messages without text but with quick replies and attachments 

1.18.3
----------
 * Hotfix: MsgParts index out of range

1.18.2
----------
 * Feat: configuration for billing queue name on env var

1.18.1
----------
 * Fix: document name when message have quick replies on whatsapp handler
 * Fix: document name when message have quick replies on facebookapp handler for whatsapp cloud api
 * Fix: backslashes for headerText, footer and ctaMessage
 * Fix: handle empty flow data to not be sent as empty object in request

1.18.0
----------
 * Search for contact and update a Teams contact with the serviceURL

1.17.0
----------
 * Feat: Email Channel Handler

1.16.0
----------
 * Upload documents to telegram
 * Feat: WhatsApp order details

1.15.0
----------
 * Add button support with url in WA

1.14.2
----------
 * Fix: Billing verification

1.14.1
----------
 * Fix: Billing queue

1.14.0
----------
 * Feat: Add support to WhatsApp Flows
 * Add support for flow messaging webhooks

1.13.0-courier-7.1.0
----------
 * Add support for interactive messages in WA

1.12.2-courier-7.1.0
----------
 * Extra cases for escape telegram markdown text messages (odd * cases).
 * Handle webhook null headers

1.12.1-courier-7.1.0
----------
 * Extra cases for escape telegram markdown text messages

1.12.0-courier-7.1.0
----------
 * Convert response_json from flow messages to json

1.11.1-courier-7.1.0
----------
 * Channel cache ttl from 1min to 5min
 * Fix flush status file for status D and V without sent on datetime

1.11.0-courier-7.1.0
----------
 * Fix local channel cache by address
 * Lock subsequent load channel from db to best use of local cache

1.10.0-courier-7.1.0
----------
 * Support for CTA message for whatsapp cloud channels

1.9.5-courier-7.1.0
----------
 * Escape telegram text messages for markdown parse mode requirements

1.9.4-courier-7.1.0
----------
 * Add telegram Markdown legacy support

1.9.3-courier-7.1.0
----------
 * Add 'S' status to updateMsgID query

1.9.2-courier-7.1.0
----------
 * Remove updates for last_seen_on
 * Remove telegram parse_mode

1.9.1-courier-7.1.0
----------
 * Add telegram parse_mode channel config for formmating text using MarkdownV2 as default

1.9.0-courier-7.1.0
----------
 * Add support for WhatsApp message sending card

1.8.1-courier-7.1.0
----------
 * Billing integration with retry and reconnect capabilities

1.8.0-courier-7.1.0
----------
 * Billing integration for all channel types, both for sending and receiving messages

1.7.3-courier-7.1.0
----------
 * Add text size check for audio and sticker

1.7.2-courier-7.1.0
----------
 * Add channel uuid attribute on weni webchat mopayload

1.7.1-courier-7.1.0
----------
 * Fix to truncate section titles to 24 characters

1.7.0-courier-7.1.0
----------
 * Send template update webhooks to Integrations

1.6.3-courier-7.1.0
----------
 * Defer db connection close on health check

1.6.2-courier-7.1.0
----------
 * Remove line break from end of text for TM
 * Add Billing integration for WAC channels with rabbitmq 

1.6.1-courier-7.1.0
----------
 * /health do health check for redis, database, sentry and s3

1.6.0-courier-7.1.0
----------
  * Support sending catalog messages in WA

1.5.3-courier-7.1.0
----------
  * Fix handling of message responses in Teams

1.5.2-courier-7.1.0
----------
  * Fix handling of text attachments for teams

1.5.1-courier-7.1.0
----------
  * Send image link in message text to Teams

1.5.0-courier-7.1.0
----------
  * Change product list structure to preserve insertion order

1.4.39-courier-7.1.0
----------
  * Fix limitation of product sections

1.4.38-courier-7.1.0
----------
  * Add nfm_reply in metadata

1.4.37-courier-7.1.0
----------
  * Use userAccessToken to send WAC messages

1.4.36-courier-7.1.0
----------
  * WAC channels update last seen on when receive callback status delivered or read

1.4.35-courier-7.1.0
----------
  * Send attachment link in Teams 

1.4.34-courier-7.1.0
----------
  * Fix sending messages with attachments and no captions

1.4.33-courier-7.1.0
----------
  * Divide searches into product sections

1.4.32-courier-7.1.0
----------
  * Fix attachment handling for Teams handler

1.4.31-courier-7.1.0
----------
  * Add other location fields in the message

1.4.30-courier-7.1.0
----------
  * Msg catalog implementations in msg and handler

1.4.29-courier-7.1.0
----------
  * Normalize strings with slashes in quick replies on wwc

1.4.28-courier-7.1.0
----------
  * Fix attFormat variable setting for WAC and WA

1.4.27-courier-7.1.0
----------
  * Add support for sending sticker to WA and WAC

1.4.26-courier-7.1.0
----------
  * Add healthcheck endpoint at c/health

1.4.25-courier-7.1.0
----------
  * Add 'V' status to check definition of sent_on

1.4.24-courier-7.1.0
----------
  * Fix Order WAC types

1.4.23-courier-7.1.0
----------
  * Support for Order in WAC

1.4.22-courier-7.1.0
----------
  * Increase test coverage in facebookapp handler

1.4.21-courier-7.1.0
----------
  * Quick Response Support and Contact Email Recovery in Teams

1.4.20-courier-7.1.0
----------
  * Support for Referrals in WA

1.4.19-courier-7.1.0
----------
  * Support for referral messages in WAC

1.4.18-courier-7.1.0
----------
  * Support send audio with text in WA 

1.4.17-courier-7.1.0
----------
  * Cache media ids for WhatsApp cloud attachments

1.4.16-courier-7.1.0
----------
  * Fix test TestMsgSuite/TestWriteAttachment

1.4.15-courier-7.1.0
----------
  * Improve URL verification for webhooks

1.4.14-courier-7.1.0
----------
  * Add support for receiving contact type messages in WAC

1.4.13-courier-7.1.0
----------
  * Use user token to download files from Slack
  * Fix maximum message size limits for WAC, FBA and IG
  * Use the new package to find out the mime type of attachments

1.4.12-courier-7.1.0
----------
  * Set Wait media channels config to empty array by default

1.4.11-courier-7.1.0
----------
  * Fix media ordenation on wait previous msg be delivered on configured channels

1.4.10-courier-7.1.0
----------
  * Add module to send webhooks for WAC and WA #2
  * Add read status for WAC and WA #3

1.4.9-courier-7.1.0
----------
  * Add logic in sender to wait previous media msg be delivered to send current msg for some channels

1.4.8-courier-7.1.0
----------
  * Fix word 'menu' in Arabic for list messages #141

1.4.7-courier-7.1.0
----------
  * Add "Menu" word translation mapping to list messages in WAC and WA channels #139

1.4.6-courier-7.1.0
----------
  * Normalize quick response strings with slashes for TG and WA channels #137
  * Fix receiving multiple media for TG, WAC and WA channels #136

1.4.5-courier-7.1.0
----------
  * Remove expiration_timestamp from moPayload in WAC #133

1.4.4-courier-7.1.0
----------
  * Add support for sending captioned attachments in WAC #131
 
1.4.3-courier-7.1.0
----------
  * Quick Replies support in the Slack handler #129

1.4.2-courier-7.1.0
----------
  * Fix URL of attachments in WAC handler #127


1.4.1-courier-7.1.0
----------  
  * Fix receiving attachments and quick replies

1.4.0-courier-7.1.0
----------  
  * Integration support with Microsoft Teams

1.3.3-courier-7.1.0
----------  
  * Media message template support, link preview and document name correction on WhatsApp Cloud #118

1.3.2-courier-7.1.0
----------
  * Fix to prevent create a new contact without extra 9 in wpp number, instead, updating if already has one with the extra 9, handled in whatsapp cloud channels #119

1.3.1-courier-7.1.0
----------
  * Fix to ensure update last_seen_on if there is no error and no failure to send the message.

1.3.0-courier-7.1.0
----------
  * Slack Bot Channel Handler
  * Whatsapp Cloud Handler

1.2.1-courier-7.1.0
----------
  * Update contact last_seen_on on send message to him

1.2.0-courier-7.1.0
----------
  * Merge tag v7.1.0 from nyaruka into our 1.1.8-courier-7.0.0

1.1.8-courier-7.0.0
----------
 * Fix whatsapp handler to update the contact URN if the wa_id returned in the send message request is different from the current URN path, avoiding creating a new contact.

1.1.7-courier-7.0.0
----------
 * Add library with greater support for detection of mime types in Whatsapp

1.1.6-courier-7.0.0
----------
 * Support for viewing sent links in Whatsapp messages

1.1.5-courier-7.0.0
----------
 * Fix sending document names in whatsapp media message templates

1.1.4-courier-7.0.0
----------
 * Add Kyrgyzstan language support in whatsapp templates

1.1.3-courier-7.0.0
----------
 * fix whatsapp uploaded attachment file name

1.1.2-courier-7.0.0
----------
 * Fix metadata fetching for new Facebook contacts

1.1.1-courier-7.0.0
----------
 * Add Instagram Handler
 * Update gocommon to v1.16.2

1.1.0-courier-7.0.0
----------
 * Fix: Gujarati whatsapp language code
 * add button layout support on viber channel

1.0.0-courier-7.0.0
----------
 * Update Dockerfile to go 1.17.5 
 * Support to facebook customer feedback template
 * Support whatsapp media message template
 * Fix to prevent requests from blocked contact generate channel log
 * Weni-Webchat handler
 * Support to build Docker image
