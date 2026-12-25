// SPDX-License-Identifier: Apache-2.0
// Two of these do every operation of reliable connections with each other, many at once, and look at every byte.
//   rdma DEVICE GID-INDEX MTU PAIRS ROUNDS [events] [shared] [patient] [to ADDRESS]
#include <arpa/inet.h>
#include <endian.h>
#include <infiniband/verbs.h>
#include <netdb.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>

#define CHECK(x) do { if (!(x)) { fprintf(stderr, "line %d: %s\n", __LINE__, #x); exit(1); } } while (0)
enum { LARGEST = 1 << 20, SLACK = 8192, SPAN = LARGEST + SLACK, PARTS = 4, MOST = 256 };

struct side { union ibv_gid gid; uint64_t at; uint32_t number, psn, key, lid; };

static struct ibv_context *context;
static struct ibv_pd *domain;
static struct ibv_cq *queue;
static struct ibv_comp_channel *channel;
static struct ibv_srq *shared;
static struct ibv_qp *pairs[MOST];
static struct ibv_mr *key;
static struct side mine[MOST], theirs[MOST];
static uint8_t *memory;  // of each pair: what it sends, takes, has written to it, and reads; and a number
static int count, wire, server;

static uint8_t *part(int pair, int which) { return memory + (size_t)pair * (PARTS * (size_t)SPAN + 4096) + which * (size_t)SPAN; }
static uint64_t *cell(int pair) { return (uint64_t *)part(pair, PARTS); }

static void fill(uint8_t *p, uint32_t size, uint32_t seed) {
	for (uint32_t i = 0; i < size; i++) p[i] = (seed += 2654435761u) >> 24;
}

static void same(uint8_t *p, uint32_t size, uint32_t seed, const char *what) {
	for (uint32_t i = 0; i < size; i++)
		if (p[i] != (uint8_t)((seed += 2654435761u) >> 24)) {
			fprintf(stderr, "%s of %u bytes is wrong from %u\n", what, size, i);
			exit(1);
		}
	CHECK(p[size] == 0xee);
}

static void talk(void *out, void *in, size_t size) {
	CHECK(write(wire, out, size) == (ssize_t)size);
	for (size_t n; size; size -= n, in = (char *)in + n) CHECK((ssize_t)(n = read(wire, in, size)) > 0);
}

static struct ibv_wc next(int events) {
	struct ibv_wc c;
	int n;
	while (!(n = ibv_poll_cq(queue, 1, &c)))
		if (events) {
			struct ibv_cq *q;
			void *x;
			CHECK(!ibv_req_notify_cq(queue, 0));
			if ((n = ibv_poll_cq(queue, 1, &c))) break;
			CHECK(!ibv_get_cq_event(channel, &q, &x));
			ibv_ack_cq_events(q, 1);
		}
	CHECK(n == 1);
	if (c.status) {
		fprintf(stderr, "request %lx: %s\n", (long)c.wr_id, ibv_wc_status_str(c.status));
		exit(1);
	}
	return c;
}

// take gives a buffer for one: at the side that takes, one of the two parts that nothing else uses.
static void take(int pair, int which, uint32_t size, uint32_t offset) {
	uint32_t head = size / 3;  // in two pieces
	struct ibv_sge s[2] = {{(uintptr_t)part(pair, which) + offset, head, key->lkey},
		{(uintptr_t)part(pair, which) + offset + head, size - head, key->lkey}};
	struct ibv_recv_wr w = {.wr_id = pair | which << 16, .sg_list = s, .num_sge = 2}, *bad;
	CHECK(shared ? !ibv_post_srq_recv(shared, &w, &bad) : !ibv_post_recv(pairs[pair], &w, &bad));
}

static void ask(int pair, enum ibv_wr_opcode o, uint8_t *at, uint32_t size, uint64_t to, uint32_t immediate, int flags) {
	struct ibv_sge s = {(uintptr_t)at, size, key->lkey};
	struct ibv_send_wr w = {.wr_id = pair | o << 16, .sg_list = &s, .num_sge = 1, .opcode = o, .send_flags = flags,
		.imm_data = htonl(immediate)}, *bad;
	if (o == IBV_WR_ATOMIC_CMP_AND_SWP || o == IBV_WR_ATOMIC_FETCH_AND_ADD) {
		w.wr.atomic.remote_addr = to, w.wr.atomic.rkey = theirs[pair].key;
		w.wr.atomic.compare_add = o == IBV_WR_ATOMIC_CMP_AND_SWP ? 7 : 5, w.wr.atomic.swap = 1000 + pair;
	} else {
		w.wr.rdma.remote_addr = to, w.wr.rdma.rkey = theirs[pair].key;
	}
	CHECK(!ibv_post_send(pairs[pair], &w, &bad));
}

static void round_of(uint32_t size, uint32_t offset, uint32_t seed, int events) {
	char ready = 1, other;
	for (int i = 0; i < count; i++) {
		memset(part(i, 1), 0xee, SPAN), memset(part(i, 2), 0xee, SPAN), memset(part(i, 3), 0xee, SPAN);
		cell(i)[0] = htole64(2);
		if (server) take(i, 1, size, offset), take(i, 3, size, offset);
		fill(part(i, 0) + offset, size, seed + i);
	}
	talk(&ready, &other, 1);
	if (server) {
		int sends = 0;
		for (int n = 0; n < 2 * count; n++) {
			struct ibv_wc c = next(events);
			CHECK(c.wc_flags & IBV_WC_WITH_IMM);
			CHECK(c.byte_len == size);
			if (c.opcode == IBV_WC_RECV) {
				uint32_t from = ntohl(c.imm_data);
				same(part(c.wr_id & 0xffff, c.wr_id >> 16) + offset, size, seed + from, "a SEND"), sends++;
			} else {
				CHECK(c.opcode == IBV_WC_RECV_RDMA_WITH_IMM);
				same(part(ntohl(c.imm_data), 2) + offset, size, seed + ntohl(c.imm_data), "a WRITE");
			}
		}
		CHECK(sends == count);
	} else {
		int wanted = 0;
		for (int i = 0; i < count; i++) {
			uint8_t *from = part(i, 0) + offset;
			int brief = size <= 64 ? IBV_SEND_INLINE : 0;
			uint64_t to = theirs[i].at + 2 * (uint64_t)SPAN + offset;
			ask(i, IBV_WR_RDMA_WRITE, from, size, to, 0, brief);
			ask(i, IBV_WR_RDMA_READ, part(i, 3) + offset, size, to, 0, IBV_SEND_SIGNALED);
			ask(i, IBV_WR_ATOMIC_FETCH_AND_ADD, (uint8_t *)(cell(i) + 1), 8, theirs[i].at + PARTS * (uint64_t)SPAN, 0,
				IBV_SEND_SIGNALED);
			ask(i, IBV_WR_ATOMIC_CMP_AND_SWP, (uint8_t *)(cell(i) + 2), 8, theirs[i].at + PARTS * (uint64_t)SPAN, 0,
				IBV_SEND_SIGNALED);
			ask(i, IBV_WR_SEND_WITH_IMM, from, size, 0, i, brief);
			ask(i, IBV_WR_RDMA_WRITE_WITH_IMM, from, size, to, i, brief | IBV_SEND_SIGNALED | IBV_SEND_SOLICITED);
			wanted += 4;
		}
		while (wanted--) next(events);
		for (int i = 0; i < count; i++) {
			same(part(i, 3) + offset, size, seed + i, "a READ");
			CHECK(le64toh(cell(i)[1]) == 2 && le64toh(cell(i)[2]) == 7);
		}
	}
	talk(&ready, &other, 1);
	if (server)
		for (int i = 0; i < count; i++) CHECK(le64toh(cell(i)[0]) == 1000 + (uint64_t)i);
}

static void join(const char *address) {
	struct sockaddr_in a = {.sin_family = AF_INET, .sin_port = htons(18600),
		.sin_addr.s_addr = address ? inet_addr(address) : INADDR_ANY};
	int one = 1;
	for (int tries = 0;; tries++) {
		int s = socket(AF_INET, SOCK_STREAM, 0);
		setsockopt(s, SOL_SOCKET, SO_REUSEADDR, &one, sizeof one);
		if (!address) {
			CHECK(!bind(s, (void *)&a, sizeof a) && !listen(s, 1) && (wire = accept(s, 0, 0)) >= 0);
			return;
		}
		if (!connect(s, (void *)&a, sizeof a)) {
			wire = s;
			return;
		}
		CHECK(tries < 100);
		close(s), usleep(100000);
	}
}

int main(int argc, char **argv) {
	int events = 0, use_shared = 0, timeout = 14, others, gid = atoi(argv[2]), mtu = atoi(argv[3]), rounds = atoi(argv[5]), last;
	const char *to = 0;
	struct ibv_device **list = ibv_get_device_list(&others);
	count = atoi(argv[4]);
	CHECK(count <= MOST);
	for (int i = 6; i < argc; i++) {
		if (!strcmp(argv[i], "events")) events = 1;
		if (!strcmp(argv[i], "shared")) use_shared = 1;
		if (!strcmp(argv[i], "patient")) timeout = 17;  // for another end that is away for some seconds
		if (!strcmp(argv[i], "to")) to = argv[++i];
	}
	server = !to;
	struct ibv_port_attr port;
	for (int i = 0; i < others; i++)
		if (!strcmp(ibv_get_device_name(list[i]), argv[1])) context = ibv_open_device(list[i]);
	CHECK(context && (domain = ibv_alloc_pd(context)) && (channel = ibv_create_comp_channel(context)));
	CHECK(queue = ibv_create_cq(context, 16 * count, 0, channel, 0));
	size_t size = count * (PARTS * (size_t)SPAN + 4096);
	CHECK(!posix_memalign((void **)&memory, 4096, size));
	CHECK(key = ibv_reg_mr(domain, memory, size, IBV_ACCESS_LOCAL_WRITE | IBV_ACCESS_REMOTE_WRITE | IBV_ACCESS_REMOTE_READ |
		IBV_ACCESS_REMOTE_ATOMIC));
	if (use_shared) {
		struct ibv_srq_init_attr a = {.attr = {.max_wr = 4 * count, .max_sge = 2}};
		CHECK(shared = ibv_create_srq(domain, &a));
	}
	for (int i = 0; i < count; i++) {
		struct ibv_qp_init_attr a = {.send_cq = queue, .recv_cq = queue, .srq = shared, .qp_type = IBV_QPT_RC,
			.cap = {.max_send_wr = 16, .max_recv_wr = 4, .max_send_sge = 2, .max_recv_sge = 2, .max_inline_data = 64}};
		CHECK(pairs[i] = ibv_create_qp(domain, &a));
		mine[i] = (struct side){.number = pairs[i]->qp_num, .psn = (0xfffff0 + i) & 0xffffff, .key = key->rkey,
			.at = (uintptr_t)part(i, 0)};
		CHECK(!ibv_query_gid(context, 1, gid, &mine[i].gid));
		CHECK(!ibv_query_port(context, 1, &port));
		mine[i].lid = port.lid;  // 0 on Ethernet
	}
	join(to);
	talk(mine, theirs, count * sizeof *mine);
	for (int i = 0; i < count; i++) {
		struct ibv_qp_attr a = {.qp_state = IBV_QPS_INIT, .port_num = 1, .qp_access_flags = IBV_ACCESS_REMOTE_WRITE |
			IBV_ACCESS_REMOTE_READ | IBV_ACCESS_REMOTE_ATOMIC};
		CHECK(!ibv_modify_qp(pairs[i], &a, IBV_QP_STATE | IBV_QP_PORT | IBV_QP_PKEY_INDEX | IBV_QP_ACCESS_FLAGS));
		a = (struct ibv_qp_attr){.qp_state = IBV_QPS_RTR,
			.path_mtu = mtu == 4096 ? IBV_MTU_4096 : mtu == 1024 ? IBV_MTU_1024 : IBV_MTU_256,
			.dest_qp_num = theirs[i].number, .rq_psn = theirs[i].psn, .max_dest_rd_atomic = 4, .min_rnr_timer = 12,
			.ah_attr = {.port_num = 1, .dlid = theirs[i].lid, .is_global = 1,
				.grh = {.dgid = theirs[i].gid, .sgid_index = gid, .hop_limit = 8}}};
		CHECK(!ibv_modify_qp(pairs[i], &a, IBV_QP_STATE | IBV_QP_AV | IBV_QP_PATH_MTU | IBV_QP_DEST_QPN | IBV_QP_RQ_PSN |
			IBV_QP_MAX_DEST_RD_ATOMIC | IBV_QP_MIN_RNR_TIMER));
		a = (struct ibv_qp_attr){.qp_state = IBV_QPS_RTS, .sq_psn = mine[i].psn, .timeout = timeout, .retry_cnt = 7,
			.rnr_retry = 7, .max_rd_atomic = 4};
		CHECK(!ibv_modify_qp(pairs[i], &a, IBV_QP_STATE | IBV_QP_SQ_PSN | IBV_QP_TIMEOUT | IBV_QP_RETRY_CNT | IBV_QP_RNR_RETRY |
			IBV_QP_MAX_QP_RD_ATOMIC));
	}
	static const uint32_t sizes[] = {0, 1, 3, 63, 64, 255, 256, 257, 1023, 1024, 1025, 4095, 4096, 4097, 8191, 8192, 8193, 65535,
		262147, LARGEST};
	last = sizeof sizes / sizeof *sizes;
	for (int r = 0; r < rounds; r++)
		for (int i = 0; i < last; i++) round_of(sizes[i], (r * 1021 + i * 509) % 4099, r * 100 + i, events);
	printf("%d pairs, %d rounds of %d sizes: all right\n", count, rounds, last);
	return 0;
}
