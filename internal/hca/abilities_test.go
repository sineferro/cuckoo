// SPDX-License-Identifier: Apache-2.0

package hca

import (
	"bytes"
	"slices"
	"testing"
)

// said is an ability by the place that Linux's mlx5_ifc.h has for it, in bits, its size there, and what the card says.
type said struct {
	what           string
	at, size, want int
}

// take reads a field bit by bit, and clears it.
func take(b []byte, at, size int) (v int) {
	for i := at; i < at+size; i++ {
		bit := byte(0x80) >> (i & 7)
		v <<= 1
		if b[i/8]&bit != 0 {
			v |= 1
		}
		b[i/8] &^= bit
	}
	return v
}

// The card says no more and no less than this, each where a driver looks for it.
func TestAbilitiesInTheirPlaces(t *testing.T) {
	var (
		general = []said{
			{"log_max_eq_sz", 224, 8, 22}, {"log_max_eq", 252, 4, 6}, {"log_max_cq_sz", 200, 8, 22}, {"log_max_cq", 219, 5, 11},
			{"log_max_mkey", 234, 6, 17}, {"log_max_pd", 811, 5, 10}, {"log_max_transport_domain", 803, 5, 10},
			{"log_max_rq", 867, 5, 10}, {"log_max_sq", 875, 5, 10}, {"log_max_tir", 883, 5, 10}, {"log_max_tis", 891, 5, 10},
			{"log_max_rqt", 907, 5, 10}, {"log_max_rqt_size", 915, 5, 8}, {"log_max_stride_sz_rq", 931, 5, 11},
			{"log_min_stride_sz_rq", 939, 5, 4}, {"log_max_stride_sz_sq", 947, 5, 6}, {"log_min_stride_sz_sq", 955, 5, 6},
			{"log_max_wq_sz", 987, 5, 15}, {"max_wqe_sz_sq", 656, 16, 1024}, {"max_wqe_sz_rq", 688, 16, 2048},
			{"num_ports", 440, 8, 1}, {"vport_counters", 385, 1, 1}, {"max_qp_cnt", 390, 10, 255},
			{"modify_rq_counter_set_id", 388, 1, 1}, {"log_pg_sz", 600, 8, 12}, {"uar_sz", 586, 6, 1}, {"bf", 608, 1, 1},
			{"log_bf_reg_size", 619, 5, 9}, {"mcam_reg", 425, 1, 1}, {"pcam_reg", 426, 1, 1}, {"log_max_srq_sz", 128, 8, 15},
			{"log_max_qp_sz", 136, 8, 15}, {"log_max_qp", 155, 5, 12}, {"log_max_srq", 171, 5, 10},
			{"max_indirection", 256, 8, 4}, {"log_max_mrw_sz", 265, 7, 63}, {"umr_extended_translation_offset", 280, 1, 1},
			{"log_max_klm_list_size", 282, 6, 16}, {"log_max_ra_req_qp", 330, 6, 4}, {"log_max_ra_res_qp", 346, 6, 4},
			{"out_of_seq_cnt", 384, 1, 1}, {"retransmission_q_counters", 386, 1, 1}, {"local_ca_ack_delay", 427, 5, 16},
			{"log_max_msg", 451, 5, 30}, {"cqe_version", 508, 4, 1}, {"cq_oi", 544, 1, 1}, {"atomic", 542, 1, 1},
			{"xrc", 572, 1, 1}, {"ud", 573, 1, 1}, {"rc", 575, 1, 1}, {"max_qp_mcg", 743, 25, 256}, {"log_max_mcg", 792, 8, 8},
			{"log_max_xrcd", 827, 5, 10},
		}
		ethernet = []said{
			{"log_max_current_uc_list", 1019, 5, 7}, {"log_max_current_mc_list", 1011, 5, 7}, {"log_max_vlan_list", 1003, 5, 12},
			{"port_type", 438, 2, 1}, {"eth_net_offloads", 540, 1, 1}, {"nic_flow_table", 422, 1, 1}, {"eth_virt", 419, 1, 1},
			{"eth_wqe_too_small", 306, 1, 1}, {"gid_table_size", 368, 16, 5}, {"roce", 541, 1, 1},
			{"disable_local_lb_uc", 993, 1, 1}, {"disable_local_lb_mc", 994, 1, 1},
		}
		infiniBand = []said{
			{"set_deth_sqpn", 568, 1, 1},
		}
		manager = []said{
			{"vport_group_manager", 416, 1, 1}, {"eswitch_manager", 423, 1, 1}, {"nic_vport_change_event", 992, 1, 1},
			{"log_max_l2_table", 1155, 5, 7},
		}
		atomics = []said{
			{"atomic_req_8B_endianness_mode", 64, 2, 1}, {"supported_atomic_req_8B_endianness_mode_1", 70, 1, 1},
			{"atomic_operations", 144, 16, 3}, {"atomic_size_qp", 176, 16, 8},
		}
		converged = []said{
			{"l3_type", 140, 4, 6}, {"roce_version", 152, 8, 4}, {"r_roce_dest_udp_port", 176, 16, 4791},
			{"r_roce_max_src_udp_port", 192, 16, 65535}, {"r_roce_min_src_udp_port", 208, 16, 49152},
			{"roce_address_table_size", 240, 16, 256},
		}
		offloads = []said{
			{"csum_cap", 0, 1, 1}, {"vlan_cap", 1, 1, 1}, {"wqe_vlan_insert", 7, 1, 1}, {"self_lb_en_modifiable", 8, 1, 1},
			{"max_lso_cap", 11, 5, 19}, {"wqe_inline_mode", 18, 2, 2}, {"rss_ind_tbl_cap", 20, 4, 8},
		}
		tables = []said{
			{"ft_support", 0, 1, 1}, {"flow_modify_en", 3, 1, 1}, {"modify_root", 4, 1, 1},
			{"identified_miss_table_mode", 5, 1, 1}, {"flow_table_modify", 6, 1, 1}, {"log_max_ft_size", 34, 6, 16},
			{"max_ft_level", 56, 8, 64}, {"log_max_ft_num", 120, 8, 10}, {"log_max_destination", 152, 8, 8},
			{"log_max_flow", 184, 8, 16},
		}
	)
	// Where the only kind of table that there is has its properties, and in those the fields to compare, whole or in part.
	inTables := func(compared ...int) (all []said) {
		const properties, whole, some = 512, 256, 384
		for _, x := range tables {
			all = append(all, said{x.what, properties + x.at, x.size, x.want})
		}
		for _, bit := range compared {
			all = append(all, said{"compares a field", properties + whole + bit, 1, 1},
				said{"compares some bits of a field", properties + some + bit, 1, 1})
		}
		return all
	}
	// The addresses, the type, the version, three fields of the tag; then of IP the addresses, fragments, protocol and class;
	// ports and flags.
	outer := []int{0, 1, 2, 3, 4, 5, 6, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22}
	const sourcePort = 31
	l := newLab(t)
	pf, vf, other := l.driver(t, 0), l.driver(t, 1), newLab(t).infiniband(t)
	for name, c := range map[string]struct {
		d     *driver
		group uint32
		want  []said
	}{
		"physical":               {pf, 0, slices.Concat(general, ethernet, manager)},
		"virtual":                {vf, 0, slices.Concat(general, ethernet, []said{{"vhca_id", 48, 16, 1}})},
		"InfiniBand":             {other, 0, slices.Concat(general, infiniBand)},
		"offloads":               {pf, 1, offloads},
		"offloads of InfiniBand": {other, 1, nil},
		"atomics":                {vf, 3, atomics},
		"atomics of InfiniBand":  {other, 3, atomics},
		"RoCE":                   {pf, 4, converged},
		"RoCE of InfiniBand":     {other, 4, nil},
		"tables":                 {vf, 7, inTables(outer...)},
		"the switch's tables":    {pf, 8, inTables(append(outer, sourcePort)...)},
		"a virtual one's switch": {vf, 8, nil},
		"what the card has not":  {pf, 12, nil},
	} {
		for _, now := range []uint32{0, 1} { // what there can be, and what there is
			b := c.d.ask(with(message(0x100, 16), 4, c.group<<1|now), 16+4096)[16:]
			for _, x := range c.want {
				if got := take(b, x.at, x.size); got != x.want {
					t.Errorf("%s: %s is %d, not %d", name, x.what, got, x.want)
				}
			}
			for at, rest := range b {
				if rest != 0 {
					t.Errorf("%s: %#x in byte %d, of which nobody knows", name, rest, at)
				}
			}
		}
	}
}

func TestAbilities(t *testing.T) {
	l := newLab(t)
	pf, vf := l.driver(t, 0), l.driver(t, 1)
	ask := func(d *driver, group uint32) []byte {
		return d.ask(with(message(0x100, 16), 4, group<<1|1), 16+4096)[16:]
	}
	const switching = 416 / 8 // vport_group_manager is its first bit
	if a, b := ask(pf, groupGeneral)[switching]>>7, ask(vf, groupGeneral)[switching]>>7; a != 1 || b != 0 {
		t.Errorf("manager of the switch: %d and %d", a, b)
	}
	const overrun = 544 / 8 // cq_oi is its first bit
	if got := ask(vf, groupGeneral)[overrun] >> 7; got != 1 {
		t.Error("does not say that completion queues may overrun")
	}
	if got := ask(pf, groupEthernet)[0] >> 6; got != 3 {
		t.Errorf("checksums and tags: %b", got)
	}
	if a, b := ask(pf, groupSwitch)[firstTables/8], ask(vf, groupSwitch)[firstTables/8]; a>>7 != 1 || b != 0 {
		t.Errorf("tables of the switch: %#x and %#x", a, b)
	}
	number := func(d *driver, of uint32) uint16 {
		return be.Uint16(d.ask(with(with(message(0x100, 16), 4, 1), 8, of), 16+4096)[16+6:])
	}
	if a, b, c := number(pf, 0), number(vf, 0), number(pf, 1<<31|1); a == b || b != c {
		t.Errorf("functions %d and %d, of which the first says that the other is %d", a, b, c)
	}
	vf.wants(with(message(0x100, 16), 8, 1<<31), badParameter)
	pf.wants(with(message(0x100, 16), 8, 1<<31|9), badParameter)
	if got := ask(pf, 12); !bytes.Equal(got, make([]byte, 4096)) {
		t.Error("claims what it does not have")
	}
}
