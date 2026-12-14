package courier

import "encoding/json"

// SellerEchoTaskType is the Mailroom contact-queue task for a message the
// seller already sent from the WhatsApp Business app.
const SellerEchoTaskType = "seller_msg_event"

// SellerEchoMetadata is the marker Mailroom uses to tell a seller echo from an
// AI-agent message and a Live Desk message. It is not a display name.
func SellerEchoMetadata() json.RawMessage {
	return json.RawMessage(`{"origin":"whatsapp_business_app"}`)
}
