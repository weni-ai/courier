package courier

import "encoding/json"

// IGDMHandoffTaskType is the Mailroom contact-queue task for an Instagram
// secondary DM that must be routed to a human, not to flows or the AI agent.
const IGDMHandoffTaskType = "ig_dm_handoff"

const (
	igDMHandoffMetadataFlag    = "ig_dm_handoff"
	igDMHandoffMetadataTrigger = "ig_dm_trigger"
)

// IGDMHandoffMetadata is the marker Mailroom uses to tell a secondary IG DM
// from an AI/flows inbound. extra keys are copied except the two reserved names.
func IGDMHandoffMetadata(trigger string, extra map[string]interface{}) json.RawMessage {
	obj := map[string]interface{}{
		igDMHandoffMetadataFlag:    true,
		igDMHandoffMetadataTrigger: trigger,
	}
	for k, v := range extra {
		if k == igDMHandoffMetadataFlag || k == igDMHandoffMetadataTrigger {
			continue
		}
		obj[k] = v
	}
	raw, err := json.Marshal(obj)
	if err != nil {
		return json.RawMessage(`{"ig_dm_handoff":true,"ig_dm_trigger":"` + trigger + `"}`)
	}
	return raw
}
