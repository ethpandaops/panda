package server

import "strings"

var parityServiceAnswers = map[string][][2]string{
	"dora.testnet.example": {
		{"/api/v1/network/overview", `{"status":"OK","data":{` +
			`"network_info":{"network_name":"testnet","config_name":"testnet","deposit_contract":"0x00","withdrawal_contract":"0x01","consolidation_contract":"0x02","genesis_time":1742213400,"genesis_root":"0x03","genesis_validators_root":"0x03"},` +
			`"current_state":{"current_slot":65,"current_epoch":2,"current_epoch_progress":3.125,"slots_per_epoch":32,"slot_duration_ms":12000,"epoch_duration_ms":384000},` +
			`"checkpoints":{"finalized_epoch":0,"justified_epoch":1},` +
			`"validator_stats":{"total_balance":64000000000,"total_active_balance":64000000000,"active_validator_count":2,"average_balance":32000000000,"total_eligible_ether":64000000000},` +
			`"forks":[{"name":"Phase0","version":"0x10000910","epoch":0,"active":true,"scheduled":true,"type":"consensus","fork_digest":"0x5df5c106"}],` +
			`"is_synced":true,"current_slot":65,"current_epoch":2,"finalized_epoch":0,"epochs_since_finality":2,"finalizing":true,` +
			`"active_validator_count":2,"total_validator_count":2,"pending_validator_count":0,"exited_validator_count":0,"data_quality_warnings":[],` +
			`"participation":{"rate":null,"source":"attestation_index","complete":false,"indexed_slots":1,"expected_slots":32},"metadata":{"slots_per_epoch":32}}}`},
		{"/api/v1/validators", `{"status":"OK","data":{"validators":[{"index":1,"public_key":"0xab","balance":32000000000,"effective_balance":32000000000,` +
			`"status":"Active","slashed":false,"withdrawable_epoch":18446744073709551615,"withdrawal_credentials":"0x01"}],` +
			`"count":1,"total_count":2,"page_index":1,"total_pages":2,"first_validator":0,"last_validator":1,"current_epoch":2,"finalized_epoch":0}}`},
		{"/api/v1/slot/", `{"status":"OK","data":{"attestationscount":1,"attesterslashingscount":0,"blockroot":"0xaa","depositscount":0,"epoch":0,` +
			`"exec_base_fee_per_gas":7,"exec_block_hash":"0xbb","exec_block_number":1,"exec_extra_data":"0x","exec_fee_recipient":"0xcc","exec_gas_limit":60000000,` +
			`"exec_gas_used":21000,"exec_transactions_count":1,"graffiti":"0x00","graffiti_text":"","parentroot":"0xdd","proposer":1,"proposerslashingscount":0,` +
			`"slot":1,"stateroot":"0xee","status":"Canonical","syncaggregate_participation":1,"voluntaryexitscount":0,"withdrawalcount":0,"blob_count":0}}`},
		{"/api/v1/epoch/", `{"status":"OK","data":{"epoch":1,"ts":1742213784,"attestationscount":64,"attesterslashingscount":0,"averagevalidatorbalance":32000000000,` +
			`"blockscount":32,"depositscount":0,"eligibleether":64000000000,"finalized":false,"globalparticipationrate":100,"missedblocks":0,"orphanedblocks":0,` +
			`"proposedblocks":32,"proposedpayloads":32,"missedpayloads":0,"proposerslashingscount":0,"scheduledblocks":0,"totalvalidatorbalance":64000000000,` +
			`"validatorscount":2,"voluntaryexitscount":0,"votedether":64000000000,"rewards_exported":0,"withdrawalcount":0}}`},
	},
	"forky.testnet.example": {
		{"/api/v1/ethereum/now", `{"data":{"slot":65,"epoch":2}}`},
		{"/api/v1/ethereum/spec", `{"data":{"network_name":"testnet","spec":{"seconds_per_slot":12,"slots_per_epoch":32,"genesis_time":"2025-03-17T12:10:00Z"}}}`},
		{"/api/v1/metadata", `{"data":{"frames":[],"nodes":["node-1"],"slots":[64],"epochs":[2],"labels":[],"pagination":{"total":1}}}`},
		{"/api/v1/frames/", `{"data":{"frame":{"metadata":{"id":"0d2855c9-cf83-4b0a-9d83-041f25d39bd5","node":"node-1","fetched_at":"2025-03-17T12:23:00Z",` +
			`"wall_clock_slot":65,"wall_clock_epoch":2,"labels":[],"consensus_client":"lighthouse","event_source":"beacon_node"},` +
			`"data":{"justified_checkpoint":{"epoch":"1","root":"0xaa"},"finalized_checkpoint":{"epoch":"0","root":"0xbb"},"fork_choice_nodes":[` +
			`{"slot":"64","block_root":"0xcc","parent_root":"0xdd","weight":"64000000000","validity":"valid","execution_block_hash":"0xee"}]}}}}`},
	},
	"tracoor.testnet.example": {
		{"/v1/api/get-config", `{"config":{"ethereum":{"config":{"repository":"","branch":"","path":""},"tools":{"ncli":{"repository":"","branch":""},"lcli":{"repository":"","branch":""},"zcli":{"fork":""}}}}}`},
		{"/v1/api/list-unique-", `{"node":["node-1"],"slot":["64"]}`},
		{"/v1/api/list-", `{"beacon_states":[{"id":"0d2855c9-cf83-4b0a-9d83-041f25d39bd5","node":"node-1","fetched_at":"2025-03-17T12:23:00Z","slot":"64","epoch":"2",` +
			`"state_root":"0xaa","node_version":"Lighthouse/v8","network":"testnet","beacon_implementation":"lighthouse","content_hash":"","verified_at":null,"content_matched_at":null}]}`},
		{"/v1/api/count-", `{"count":"1"}`},
	},
}

func parityServiceAnswer(host, path, fallback string) string {
	for _, answer := range parityServiceAnswers[host] {
		if strings.HasPrefix(path, answer[0]) {
			return answer[1]
		}
	}

	return fallback
}
