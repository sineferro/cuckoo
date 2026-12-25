// SPDX-License-Identifier: Apache-2.0

package hca

import (
	"github.com/sineferro/cuckoo/internal/bits"
	"github.com/sineferro/cuckoo/internal/roce"
	"github.com/sineferro/cuckoo/internal/steering"
)

// ability is a field of what an adapter says that it can do.
type ability struct {
	what  string
	field bits.Field
	value uint64
}

const (
	logUnicast   = 7 // addresses of a port
	logMulticast = 7
	logVLANs     = 12
	logL2        = 7
	logLongest   = 19 // of what is cut into segments: all that Linux ever gives at once
)

// general is what every function says of itself, whatever its port. What is not here is 0, which is to say: not there.
var general = []ability{
	{"log_max_eq_sz", bits.Field{At: 224, Size: 8}, logQueueSize},
	{"log_max_eq", bits.Field{At: 252, Size: 4}, logEQs},
	{"log_max_cq_sz", bits.Field{At: 200, Size: 8}, logQueueSize},
	{"log_max_cq", bits.Field{At: 219, Size: 5}, logQueues + 1},
	{"log_max_mkey", bits.Field{At: 234, Size: 6}, logKeys},
	{"log_max_pd", bits.Field{At: 811, Size: 5}, logQueues},
	{"log_max_transport_domain", bits.Field{At: 803, Size: 5}, logQueues},
	{"log_max_rq", bits.Field{At: 867, Size: 5}, logQueues},
	{"log_max_sq", bits.Field{At: 875, Size: 5}, logQueues},
	{"log_max_tir", bits.Field{At: 883, Size: 5}, logQueues},
	{"log_max_tis", bits.Field{At: 891, Size: 5}, logQueues},
	{"log_max_rqt", bits.Field{At: 907, Size: 5}, logQueues},
	{"log_max_rqt_size", bits.Field{At: 915, Size: 5}, logTable},
	{"log_max_stride_sz_rq", bits.Field{At: 931, Size: 5}, maxStride},
	{"log_min_stride_sz_rq", bits.Field{At: 939, Size: 5}, minRQStride},
	{"log_max_stride_sz_sq", bits.Field{At: 947, Size: 5}, logBlock},
	{"log_min_stride_sz_sq", bits.Field{At: 955, Size: 5}, logBlock},
	{"log_max_wq_sz", bits.Field{At: 987, Size: 5}, logWorkSize},
	{"max_wqe_sz_sq", bits.Field{At: 656, Size: 16}, maxRequest},
	{"max_wqe_sz_rq", bits.Field{At: 688, Size: 16}, 1 << maxStride},
	{"num_ports", bits.Field{At: 440, Size: 8}, 1},
	{"vport_counters", bits.Field{At: 385, Size: 1}, 1},
	{"max_qp_cnt", bits.Field{At: 390, Size: 10}, maxCounters - 1},
	{"modify_rq_counter_set_id", bits.Field{At: 388, Size: 1}, 1},
	{"log_pg_sz", bits.Field{At: 600, Size: 8}, 12},
	{"uar_sz", bits.Field{At: 586, Size: 6}, logBAR - 20}, // of megabytes
	{"bf", bits.Field{At: 608, Size: 1}, 1},
	{"log_bf_reg_size", bits.Field{At: 619, Size: 5}, 9},
	{"mcam_reg", bits.Field{At: 425, Size: 1}, 1},
	{"pcam_reg", bits.Field{At: 426, Size: 1}, 1},
	{"log_max_srq_sz", bits.Field{At: 128, Size: 8}, logWorkSize},
	{"log_max_qp_sz", bits.Field{At: 136, Size: 8}, logWorkSize},
	{"log_max_qp", bits.Field{At: 155, Size: 5}, logPairs},
	{"log_max_srq", bits.Field{At: 171, Size: 5}, logQueues},
	{"max_indirection", bits.Field{At: 256, Size: 8}, maxDepth},
	{"log_max_mrw_sz", bits.Field{At: 265, Size: 7}, 63},
	{"umr_extended_translation_offset", bits.Field{At: 280, Size: 1}, 1},
	{"log_max_klm_list_size", bits.Field{At: 282, Size: 6}, 16},
	{"log_max_ra_req_qp", bits.Field{At: 330, Size: 6}, logReads},
	{"log_max_ra_res_qp", bits.Field{At: 346, Size: 6}, logReads},
	{"out_of_seq_cnt", bits.Field{At: 384, Size: 1}, 1},
	{"retransmission_q_counters", bits.Field{At: 386, Size: 1}, 1},
	{"local_ca_ack_delay", bits.Field{At: 427, Size: 5}, 16},
	{"log_max_msg", bits.Field{At: 451, Size: 5}, logMessage},
	{"cqe_version", bits.Field{At: 508, Size: 4}, 1},
	{"cq_oi", bits.Field{At: 544, Size: 1}, 1},
	{"atomic", bits.Field{At: 542, Size: 1}, 1},
	{"xrc", bits.Field{At: 572, Size: 1}, 1}, // for the shared queues of its kind, without which no driver starts
	{"ud", bits.Field{At: 573, Size: 1}, 1},
	{"rc", bits.Field{At: 575, Size: 1}, 1},
	{"max_qp_mcg", bits.Field{At: 743, Size: 25}, maxMembers},
	{"log_max_mcg", bits.Field{At: 792, Size: 8}, logGroups},
	{"log_max_xrcd", bits.Field{At: 827, Size: 5}, logQueues},
}

// Of these two a function says one, by the kind of its port.
var ofEthernet = []ability{
	{"log_max_current_uc_list", bits.Field{At: 1019, Size: 5}, logUnicast},
	{"log_max_current_mc_list", bits.Field{At: 1011, Size: 5}, logMulticast},
	{"log_max_vlan_list", bits.Field{At: 1003, Size: 5}, logVLANs},
	{"port_type", bits.Field{At: 438, Size: 2}, 1},
	{"eth_net_offloads", bits.Field{At: 540, Size: 1}, 1},
	{"nic_flow_table", bits.Field{At: 422, Size: 1}, 1},
	{"eth_virt", bits.Field{At: 419, Size: 1}, 1},
	{"eth_wqe_too_small", bits.Field{At: 306, Size: 1}, 1},
	{"gid_table_size", bits.Field{At: 368, Size: 16}, 5}, // eight times two to this
	{"roce", bits.Field{At: 541, Size: 1}, 1},
	{"disable_local_lb_uc", bits.Field{At: 993, Size: 1}, 1},
	{"disable_local_lb_mc", bits.Field{At: 994, Size: 1}, 1},
}

// A port of this kind has eight GIDs and 128 partitions, which are 0 in their fields.
var ofInfiniBand = []ability{
	{"set_deth_sqpn", bits.Field{At: 568, Size: 1}, 1},
}

var atomics = []ability{
	{"atomic_req_8B_endianness_mode", bits.Field{At: 64, Size: 2}, 1}, // results are in the machine's own order
	{"supported_atomic_req_8B_endianness_mode_1", bits.Field{At: 70, Size: 1}, 1},
	{"atomic_operations", bits.Field{At: 144, Size: 16}, 1<<0 | 1<<1}, // compare and swap, fetch and add
	{"atomic_size_qp", bits.Field{At: 176, Size: 16}, 8},
}

var converged = []ability{
	{"l3_type", bits.Field{At: 140, Size: 4}, 1<<1 | 1<<2}, // IPv4 and IPv6
	{"roce_version", bits.Field{At: 152, Size: 8}, 1 << 2}, // only over UDP
	{"r_roce_dest_udp_port", bits.Field{At: 176, Size: 16}, roce.Port},
	{"r_roce_max_src_udp_port", bits.Field{At: 192, Size: 16}, 0xffff},
	{"r_roce_min_src_udp_port", bits.Field{At: 208, Size: 16}, leastPort},
	{"roce_address_table_size", bits.Field{At: 240, Size: 16}, maxAddresses},
}

// manager is what the physical function has besides.
var manager = []ability{
	{"vport_group_manager", bits.Field{At: 416, Size: 1}, 1},
	{"eswitch_manager", bits.Field{At: 423, Size: 1}, 1},
	{"nic_vport_change_event", bits.Field{At: 992, Size: 1}, 1},
	{"log_max_l2_table", bits.Field{At: 1155, Size: 5}, logL2},
}

var ethernet = []ability{
	{"csum_cap", bits.Field{At: 0, Size: 1}, 1},
	{"vlan_cap", bits.Field{At: 1, Size: 1}, 1},
	{"wqe_vlan_insert", bits.Field{At: 7, Size: 1}, 1},
	{"self_lb_en_modifiable", bits.Field{At: 8, Size: 1}, 1},
	{"max_lso_cap", bits.Field{At: 11, Size: 5}, logLongest},
	{"wqe_inline_mode", bits.Field{At: 18, Size: 2}, 1 << 1}, // no headers need to be in a request
	{"rss_ind_tbl_cap", bits.Field{At: 20, Size: 4}, logTable},
}

// tables is what can be done with flow tables of either kind. Which fields can be compared is what steering.Key has.
var tables = []ability{
	{"ft_support", bits.Field{At: 0, Size: 1}, 1},
	{"flow_modify_en", bits.Field{At: 3, Size: 1}, 1},
	{"modify_root", bits.Field{At: 4, Size: 1}, 1},
	{"identified_miss_table_mode", bits.Field{At: 5, Size: 1}, 1},
	{"flow_table_modify", bits.Field{At: 6, Size: 1}, 1},
	{"log_max_ft_size", bits.Field{At: 34, Size: 6}, steering.LogEntries},
	{"max_ft_level", bits.Field{At: 56, Size: 8}, 64},
	{"log_max_ft_num", bits.Field{At: 120, Size: 8}, steering.LogTables},
	{"log_max_destination", bits.Field{At: 152, Size: 8}, logDestinations},
	{"log_max_flow", bits.Field{At: 184, Size: 8}, steering.LogEntries},
	{"outer_dmac to outer_first_vid", bits.Field{At: 256, Size: 7}, 1<<7 - 1},
	{"outer_sip to outer_tcp_flags", bits.Field{At: 268, Size: 11}, 1<<11 - 1},
	{"outer_dmac to outer_first_vid, some bits only", bits.Field{At: 384, Size: 7}, 1<<7 - 1},
	{"outer_sip to outer_tcp_flags, some bits only", bits.Field{At: 396, Size: 11}, 1<<11 - 1},
}

// switched is what tables between functions can compare besides.
var switched = []ability{
	{"source_eswitch_port", bits.Field{At: 287, Size: 1}, 1},
	{"source_eswitch_port, some bits only", bits.Field{At: 415, Size: 1}, 1},
}

// The groups of abilities that a driver can ask for. Of others there are none.
const (
	groupGeneral  = 0
	groupEthernet = 1
	groupAtomics  = 3
	groupRoCE     = 4
	groupTables   = 7
	groupSwitch   = 8

	firstTables = 512 // where in the last two groups the only kind of table is that there is
)

func (f *Function) abilities(in, out []byte) status {
	of, s := f.target(in) // a driver asks for those of other functions too
	if s != ok {
		return s
	}
	b := out[inline:]
	say := func(at int, which ...[]ability) {
		for _, list := range which {
			for _, a := range list {
				a.field.In(at).Put(b, a.value)
			}
		}
	}
	group := operation(in) >> 1
	if f.nic.port.InfiniBand && group != groupGeneral && group != groupAtomics {
		return ok
	}
	switch group {
	case groupGeneral:
		say(0, general)
		switch {
		case f.nic.port.InfiniBand:
			say(0, ofInfiniBand)
		case of.physical():
			say(0, ofEthernet, manager)
		default:
			say(0, ofEthernet)
		}
		number := bits.Field{At: 48, Size: 16} // by which a driver tells functions apart
		number.Put(b, uint64(of.number))
	case groupEthernet:
		say(0, ethernet)
	case groupAtomics:
		say(0, atomics)
	case groupRoCE:
		say(0, converged)
	case groupTables:
		say(firstTables, tables)
	case groupSwitch:
		if of.physical() {
			say(firstTables, tables, switched)
		}
	}
	return ok
}
