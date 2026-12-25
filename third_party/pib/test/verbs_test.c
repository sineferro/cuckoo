/*
 * verbs_test.c - What the card does to data, between two hosts or on one
 *
 * Copyright (c) 2026 Nick Cammorato
 * Part of cuckoo's changes to pib, 2026.
 *
 * This code is licenced under the GPL version 2 or BSD license.
 *
 *   verbs_test DEVICE            on one host, and
 *   verbs_test DEVICE HOST       on the other
 */
#include <arpa/inet.h>
#include <errno.h>
#include <infiniband/verbs.h>
#include <netdb.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/socket.h>
#include <time.h>
#include <unistd.h>

#define SIZE	(8 << 20)
#define PORT	"18777"

struct side {
	uint32_t qpn, ud_qpn, rkey, gone_rkey, small_rkey;
	uint16_t lid;
	uint64_t addr;
};

static struct ibv_context *ctx;
static struct ibv_pd *pd;
static struct ibv_cq *cq;
static struct ibv_qp *qp, *ud;
static struct ibv_mr *mr;
static unsigned char *buf;
static struct side me, peer;
static int sock, failed, tests;

#define NEED(x)	do { if (!(x)) { fprintf(stderr, "%s:%d: %s: %s\n", __FILE__, __LINE__, #x, strerror(errno)); exit(2); } } while (0)

static void check(int ok, const char *what, long n)
{
	tests++;
	if (!ok) {
		failed++;
		printf("FAIL %s %ld\n", what, n);
	}
}

static double now(void)
{
	struct timespec t;

	clock_gettime(CLOCK_MONOTONIC, &t);
	return t.tv_sec + t.tv_nsec / 1e9;
}

static void sync_peer(void)
{
	char c = 'x';

	NEED(write(sock, &c, 1) == 1);
	NEED(read(sock, &c, 1) == 1);
}

static unsigned char pattern(size_t i, int seed)
{
	return (i * 131 + (i >> 8) * 17 + (i >> 16) + seed) & 0xff;
}

static void fill(unsigned char *p, size_t n, int seed)
{
	for (size_t i = 0; i < n; i++)
		p[i] = pattern(i, seed);
}

static int same(const unsigned char *p, size_t n, int seed)
{
	for (size_t i = 0; i < n; i++)
		if (p[i] != pattern(i, seed)) {
			printf("byte %zu of %zu is %02x, not %02x\n", i, n, p[i], pattern(i, seed));
			return 0;
		}
	return 1;
}

/* A completion within 20 s, or status -1 */
static struct ibv_wc done(void)
{
	struct ibv_wc wc = {0};
	double end = now() + 20;
	int n;

	while ((n = ibv_poll_cq(cq, 1, &wc)) == 0 && now() < end)
		;
	if (n != 1)
		wc.status = -1;
	return wc;
}

static struct ibv_qp *new_qp(enum ibv_qp_type type)
{
	struct ibv_qp_init_attr a = {
		.send_cq = cq, .recv_cq = cq, .qp_type = type,
		.cap = { .max_send_wr = 64, .max_recv_wr = 64, .max_send_sge = 4, .max_recv_sge = 4, .max_inline_data = 256 },
	};
	struct ibv_qp *q = ibv_create_qp(pd, &a);

	NEED(q);
	return q;
}

static void connect_rc(void)
{
	struct ibv_qp_attr a = {
		.qp_state = IBV_QPS_INIT, .port_num = 1,
		.qp_access_flags = IBV_ACCESS_REMOTE_READ | IBV_ACCESS_REMOTE_WRITE | IBV_ACCESS_REMOTE_ATOMIC,
	};

	NEED(!ibv_modify_qp(qp, &a, IBV_QP_STATE | IBV_QP_PKEY_INDEX | IBV_QP_PORT | IBV_QP_ACCESS_FLAGS));
	memset(&a, 0, sizeof(a));
	a.qp_state = IBV_QPS_RTR;
	a.path_mtu = IBV_MTU_1024;
	a.dest_qp_num = peer.qpn;
	a.max_dest_rd_atomic = 4;
	a.min_rnr_timer = 12;
	a.ah_attr.dlid = peer.lid;
	a.ah_attr.port_num = 1;
	NEED(!ibv_modify_qp(qp, &a, IBV_QP_STATE | IBV_QP_AV | IBV_QP_PATH_MTU | IBV_QP_DEST_QPN | IBV_QP_RQ_PSN |
			    IBV_QP_MAX_DEST_RD_ATOMIC | IBV_QP_MIN_RNR_TIMER));
	a.qp_state = IBV_QPS_RTS;
	a.timeout = 14;
	a.retry_cnt = 7;
	a.rnr_retry = 7;
	a.max_rd_atomic = 4;
	NEED(!ibv_modify_qp(qp, &a, IBV_QP_STATE | IBV_QP_TIMEOUT | IBV_QP_RETRY_CNT | IBV_QP_RNR_RETRY | IBV_QP_SQ_PSN |
			    IBV_QP_MAX_QP_RD_ATOMIC));
}

static void start_ud(void)
{
	struct ibv_qp_attr a = { .qp_state = IBV_QPS_INIT, .port_num = 1, .qkey = 0x1234 };

	NEED(!ibv_modify_qp(ud, &a, IBV_QP_STATE | IBV_QP_PKEY_INDEX | IBV_QP_PORT | IBV_QP_QKEY));
	a.qp_state = IBV_QPS_RTR;
	NEED(!ibv_modify_qp(ud, &a, IBV_QP_STATE));
	a.qp_state = IBV_QPS_RTS;
	NEED(!ibv_modify_qp(ud, &a, IBV_QP_STATE | IBV_QP_SQ_PSN));
}

static int post(struct ibv_qp *q, enum ibv_wr_opcode op, size_t n, int flags, struct ibv_send_wr *more)
{
	/* In three pieces, one of them empty */
	struct ibv_sge s[3] = {
		{ (uintptr_t)buf, n / 3, mr->lkey }, { (uintptr_t)buf, 0, 0 }, { (uintptr_t)buf + n / 3, n - n / 3, mr->lkey },
	};
	struct ibv_send_wr w = more ? *more : (struct ibv_send_wr){0}, *bad;

	w.opcode = op;
	w.send_flags = flags;
	w.sg_list = s;
	w.num_sge = 3;
	w.imm_data = htonl(n);
	if (op != IBV_WR_SEND && op != IBV_WR_SEND_WITH_IMM && !w.wr.rdma.rkey) {
		w.wr.rdma.remote_addr = peer.addr + SIZE;
		w.wr.rdma.rkey = peer.rkey;
	}
	return ibv_post_send(q, &w, &bad);
}

static void post_recv(struct ibv_qp *q, size_t offset, size_t n)
{
	struct ibv_sge s = { (uintptr_t)buf + offset, n, mr->lkey };
	struct ibv_recv_wr w = { .sg_list = &s, .num_sge = 1 }, *bad;

	NEED(!ibv_post_recv(q, &w, &bad));
}

static uint64_t atomic_op(enum ibv_wr_opcode op, uint64_t a, uint64_t b)
{
	struct ibv_sge s = { (uintptr_t)buf, 8, mr->lkey };
	struct ibv_send_wr w = { .opcode = op, .send_flags = IBV_SEND_SIGNALED, .sg_list = &s, .num_sge = 1 }, *bad;
	uint64_t v;

	w.wr.atomic.remote_addr = peer.addr + SIZE;
	w.wr.atomic.rkey = peer.rkey;
	w.wr.atomic.compare_add = a;
	w.wr.atomic.swap = b;
	NEED(!ibv_post_send(qp, &w, &bad));
	check(done().status == IBV_WC_SUCCESS, "atomic completes", op);
	memcpy(&v, buf, 8);
	return v;
}

static const size_t sizes[] = { 0, 1, 3, 4, 255, 1023, 1024, 1025, 2048, 4097, 65536, 300001, SIZE };
#define NSIZES	(sizeof(sizes) / sizeof(sizes[0]))

int main(int argc, char **argv)
{
	struct ibv_device **list = ibv_get_device_list(NULL);
	struct ibv_port_attr port;
	struct ibv_mr *gone;
	struct ibv_wc wc;
	int client = argc > 2, i;
	size_t k;

	NEED(argc > 1 && list);
	for (i = 0; list[i] && strcmp(ibv_get_device_name(list[i]), argv[1]); i++)
		;
	NEED(list[i]);
	NEED(ctx = ibv_open_device(list[i]));
	NEED(!ibv_query_port(ctx, 1, &port));
	NEED(pd = ibv_alloc_pd(ctx));
	NEED(cq = ibv_create_cq(ctx, 256, NULL, NULL, 0));
	NEED(!posix_memalign((void **)&buf, 4096, 2 * SIZE + 4096));
	memset(buf, 0, 2 * SIZE + 4096);
	NEED(mr = ibv_reg_mr(pd, buf, 2 * SIZE + 4096, IBV_ACCESS_LOCAL_WRITE | IBV_ACCESS_REMOTE_READ |
			     IBV_ACCESS_REMOTE_WRITE | IBV_ACCESS_REMOTE_ATOMIC));
	NEED(gone = ibv_reg_mr(pd, buf, SIZE, IBV_ACCESS_LOCAL_WRITE | IBV_ACCESS_REMOTE_READ));
	qp = new_qp(IBV_QPT_RC);
	ud = new_qp(IBV_QPT_UD);
	me = (struct side){ .qpn = qp->qp_num, .ud_qpn = ud->qp_num, .rkey = mr->rkey, .gone_rkey = gone->rkey,
			    .lid = port.lid, .addr = (uintptr_t)buf };

	struct addrinfo *ai, hints = { .ai_family = AF_INET, .ai_socktype = SOCK_STREAM, .ai_flags = client ? 0 : AI_PASSIVE };
	NEED(!getaddrinfo(client ? argv[2] : NULL, PORT, &hints, &ai));
	if (client) {
		for (i = 0; i < 100; i++) {
			NEED((sock = socket(AF_INET, SOCK_STREAM, 0)) >= 0);
			if (!connect(sock, ai->ai_addr, ai->ai_addrlen))
				break;
			close(sock);
			usleep(100000);
		}
		NEED(i < 100);
	} else {
		int l = socket(AF_INET, SOCK_STREAM, 0), one = 1;

		setsockopt(l, SOL_SOCKET, SO_REUSEADDR, &one, sizeof(one));
		NEED(!bind(l, ai->ai_addr, ai->ai_addrlen) && !listen(l, 1));
		NEED((sock = accept(l, NULL, NULL)) >= 0);
	}
	NEED(write(sock, &me, sizeof(me)) == sizeof(me));
	NEED(recv(sock, &peer, sizeof(peer), MSG_WAITALL) == sizeof(peer));
	connect_rc();
	start_ud();
	sync_peer();

	/* SEND, first with a receive that comes late */
	for (k = 0; k < NSIZES; k++) {
		if (client) {
			fill(buf, sizes[k], k);
			NEED(!post(qp, IBV_WR_SEND_WITH_IMM, sizes[k], IBV_SEND_SIGNALED, NULL));
			check(done().status == IBV_WC_SUCCESS, "send completes", sizes[k]);
		} else {
			if (k == 1)
				usleep(200000);
			memset(buf, 0xee, sizes[k]);
			post_recv(qp, 0, SIZE);
			wc = done();
			check(wc.status == IBV_WC_SUCCESS && wc.byte_len == sizes[k] && ntohl(wc.imm_data) == sizes[k] &&
			      same(buf, sizes[k], k), "send arrives", sizes[k]);
		}
		sync_peer();
	}

	/* RDMA WRITE, told of by an unsignaled send after it; then RDMA READ of the same */
	for (k = 0; k < NSIZES; k++) {
		if (client) {
			fill(buf, sizes[k], k + 50);
			sync_peer();
			NEED(!post(qp, IBV_WR_RDMA_WRITE, sizes[k], 0, NULL));
			NEED(!post(qp, IBV_WR_SEND, 0, IBV_SEND_SIGNALED, NULL));
			check(done().status == IBV_WC_SUCCESS, "write completes", sizes[k]);
			sync_peer();
			memset(buf, 0xee, sizes[k]);
			NEED(!post(qp, IBV_WR_RDMA_READ, sizes[k], IBV_SEND_SIGNALED, NULL));
			check(done().status == IBV_WC_SUCCESS && same(buf, sizes[k], k + 50), "read", sizes[k]);
		} else {
			memset(buf + SIZE, 0xee, sizes[k]);
			post_recv(qp, 0, SIZE);
			sync_peer();
			check(done().status == IBV_WC_SUCCESS && same(buf + SIZE, sizes[k], k + 50), "write arrives", sizes[k]);
			sync_peer();
		}
		sync_peer();
	}

	/* Many at once, sends that nobody asked to hear of between reads */
	if (client) {
		sync_peer();
		for (i = 0; i < 16; i++)
			NEED(!post(qp, i % 2 ? IBV_WR_RDMA_READ : IBV_WR_SEND, 5000, i % 2 ? IBV_SEND_SIGNALED : 0, NULL));
		for (i = 0; i < 8; i++)
			check(done().status == IBV_WC_SUCCESS, "read among sends", i);
	} else {
		for (i = 0; i < 8; i++)
			post_recv(qp, 0, SIZE);
		sync_peer();
		for (i = 0; i < 8; i++)
			check(done().status == IBV_WC_SUCCESS, "send among reads", i);
	}
	sync_peer();

	/* Atomics */
	if (client) {
		sync_peer();
		check(atomic_op(IBV_WR_ATOMIC_CMP_AND_SWP, 1, 99) == 7, "compare that fails gives the old value", 0);
		check(atomic_op(IBV_WR_ATOMIC_CMP_AND_SWP, 7, 40) == 7, "compare that fits gives the old value", 0);
		check(atomic_op(IBV_WR_ATOMIC_FETCH_AND_ADD, 2, 0) == 40, "add gives the old value", 0);
		sync_peer();
	} else {
		uint64_t v = 7;

		memcpy(buf + SIZE, &v, 8);
		sync_peer();
		sync_peer();
		memcpy(&v, buf + SIZE, 8);
		check(v == 42, "memory after atomics", v);
	}
	sync_peer();

	/* Inline data: from the program's memory, and from nowhere else */
	if (client) {
		struct ibv_sge s = { (uintptr_t)buf, 200, 0 };
		struct ibv_send_wr w = { .opcode = IBV_WR_SEND, .send_flags = IBV_SEND_SIGNALED | IBV_SEND_INLINE,
					 .sg_list = &s, .num_sge = 1 }, *bad;

		fill(buf, 200, 9);
		sync_peer();
		NEED(!ibv_post_send(qp, &w, &bad));
		check(done().status == IBV_WC_SUCCESS, "inline send", 0);
		s.addr = 0x10;
		check(ibv_post_send(qp, &w, &bad) == EFAULT, "inline from no memory", errno);
		s.addr = 0xffffffff81000000;
		check(ibv_post_send(qp, &w, &bad) == EFAULT, "inline from the kernel's memory", errno);
		s.addr = (uintptr_t)buf;
		s.length = 257;
		check(ibv_post_send(qp, &w, &bad) != 0, "inline that is too long", errno);
		check(post(qp, IBV_WR_SEND_WITH_INV, 100, IBV_SEND_SIGNALED, NULL) != 0, "send with invalidate is refused", errno);
	} else {
		post_recv(qp, 0, SIZE);
		sync_peer();
		check(done().status == IBV_WC_SUCCESS && same(buf, 200, 9), "inline arrives", 0);
	}
	sync_peer();

	/* UD: what has no room is lost, and the receive is still there for the next; the handle goes at once */
	if (client) {
		struct ibv_ah_attr aa = { .dlid = peer.lid, .port_num = 1 };
		struct ibv_send_wr w = { .wr.ud = { .remote_qpn = peer.ud_qpn, .remote_qkey = 0x1234 } };

		sync_peer();
		for (i = 0; i < 2; i++) {
			fill(buf, i ? 100 : 2000, i);
			NEED(w.wr.ud.ah = ibv_create_ah(pd, &aa));
			NEED(!post(ud, IBV_WR_SEND, i ? 100 : 2000, IBV_SEND_SIGNALED, &w));
			ibv_destroy_ah(w.wr.ud.ah);
			check(done().status == IBV_WC_SUCCESS, "ud send", i);
		}
	} else {
		post_recv(ud, 0, 40 + 100);
		sync_peer();
		wc = done();
		check(wc.status == IBV_WC_SUCCESS && wc.byte_len == 140 && same(buf + 40, 100, 1), "ud arrives", wc.byte_len);
	}
	sync_peer();

	/* A program is no subnet manager. It ends the UD queue pair */
	if (client) {
		struct ibv_ah_attr aa = { .dlid = peer.lid, .port_num = 1 };
		struct ibv_send_wr w = { .wr.ud = { .remote_qpn = 0, .remote_qkey = 0 } };

		NEED(w.wr.ud.ah = ibv_create_ah(pd, &aa));
		NEED(!post(ud, IBV_WR_SEND, 100, IBV_SEND_SIGNALED, &w));
		wc = done();
		check(wc.status == IBV_WC_LOC_QP_OP_ERR, "ud send to QP0 is refused", wc.status);
		ibv_destroy_ah(w.wr.ud.ah);
	}

	/* A group takes as many as get its datagrams, and tells the next one so */
	{
		union ibv_gid group = { .raw = { 0xff, 0x12, 0xa0, 0x1b, [15] = 0x77 } };
		struct ibv_qp *member[129];

		for (i = 0; i < 129; i++) {
			int err;

			member[i] = new_qp(IBV_QPT_UD);
			err = ibv_attach_mcast(member[i], &group, 0xc3ff);
			if (i == 0 || i >= 127)
				check(i < 128 ? !err : err != 0, "join as the n-th", i + 1);
		}
		for (i = 0; i < 129; i++)
			ibv_destroy_qp(member[i]);
	}
	sync_peer();

	/* Last, as it ends the queue pair: memory that is not registered any more. It says so at once. */
	if (!client)
		ibv_dereg_mr(gone);
	sync_peer();
	if (client) {
		struct ibv_send_wr w = { .wr.rdma = { .remote_addr = peer.addr, .rkey = peer.gone_rkey } };
		double t = now();

		NEED(!post(qp, IBV_WR_RDMA_READ, 100, IBV_SEND_SIGNALED, &w));
		wc = done();
		check(wc.status == IBV_WC_REM_ACCESS_ERR, "read of what is gone", wc.status);
		check(now() - t < 1, "refusal comes at once (ms)", (now() - t) * 1000);
	}
	sync_peer();

	printf("%d checks, %d failed\n", tests, failed);
	return failed != 0;
}
