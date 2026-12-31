/*
 * pib_thread.c - Kernel threads process
 *
 * Copyright (c) 2013-2015 Minoru NAKAMURA <nminoru@nminoru.jp>
 * Changed for cuckoo, 2026: README.md says what.
 *
 * This code is licenced under the GPL version 2 or BSD license.
 */
#include <linux/module.h>
#include <linux/init.h>
#include <linux/version.h>
#include <linux/bitmap.h>
#include <linux/timer.h>
#include <linux/slab.h>
#include <linux/vmalloc.h>
#include <linux/errno.h>
#include <linux/netdevice.h>
#include <linux/inetdevice.h>
#include <linux/rtnetlink.h>
#include <linux/if_vlan.h>
#include <linux/random.h>
#include <linux/kthread.h>
#include <net/sock.h> /* for struct sock */
#include <rdma/ib_user_verbs.h>
#include <rdma/ib_pack.h>

#include "pib.h"
#include "pib_spinlock.h"
#include "pib_packet.h"
#include "pib_trace.h"


static int kthread_routine(void *data);
static void kthread_routine_iteration(struct pib_dev *dev);
static int create_socket(struct pib_dev *dev, u8 port_num);
static void release_socket(struct pib_dev *dev, u8 port_num);
static void process_on_qp_scheduler(struct pib_dev *dev);
static int process_new_send_wr(struct pib_qp *qp);
static int process_send_wr(struct pib_dev *dev, struct pib_qp *qp, struct pib_send_wqe *send_wqe);
static int receive_packet(struct pib_dev *dev, u8 port_num);
static void process_incoming_message(struct pib_dev *dev, u8 port_num, void *buffer, int packet_size);
static void process_incoming_message_per_qp(struct pib_dev *dev, u8 port_num, u16 dlid, u32 dest_qp_num, struct pib_packet_lrh *lrh, struct ib_grh *grh, struct pib_packet_bth *bth, void *buffer, int size);
static void connect_pibnetd(struct pib_dev *dev, u8 port_num);
static void disconnect_pibnetd(struct pib_dev *dev, u8 port_num);
static void send_raw_packet_to_pibnetd(struct pib_dev *dev, u8 port_num, bool disconnect);
static void process_raw_packet(struct pib_dev *dev, u8 port_num, void *buffer, int size);
static void process_on_wq_scheduler(struct pib_dev *dev);
static void process_sendmsg(struct pib_dev *dev);
static void clear_padding(void *buffer, size_t size);
static void sock_data_ready_callback(struct sock *sk);
static void link_changed(struct pib_dev *dev, u8 port_num, bool up);


static int send_buffer_size = PIB_SEND_BUFFER_SIZE;
module_param_named(send_buffer_size, send_buffer_size, int, S_IRUGO);
MODULE_PARM_DESC(send_buffer_size, "Bytes of send buffer");

static int recv_buffer_size = PIB_RECV_BUFFER_SIZE;
module_param_named(recv_buffer_size, recv_buffer_size, int, S_IRUGO);
MODULE_PARM_DESC(recv_buffer_size, "Bytes of recv buffer");

static int pib_nice = PIB_DEFAULT_NICE;
module_param_named(nice, pib_nice, int, 0644);
MODULE_PARM_DESC(nice, "kthread priority (from -19 to 20)");


int pib_create_kthread(struct pib_dev *dev)
{
	int i, j, ret;
	struct task_struct *task;

	dev->thread.send_buffer	   = vmalloc(PIB_PACKET_BUFFER);
	if (!dev->thread.send_buffer) {
		ret = -ENOMEM;
		goto err_send_vmalloc;
	}

	dev->thread.recv_buffer	   = vmalloc(PIB_PACKET_BUFFER);
	if (!dev->thread.recv_buffer) {
		ret = -ENOMEM;
		goto err_recv_vmalloc;
	}

	for (i=0 ; i < dev->ib_dev.phys_port_cnt ; i++) {
		ret = create_socket(dev, i + 1);
		if (ret < 0)
			goto err_sock;
	}

	task = kthread_create(kthread_routine, dev, "pib_%d", dev->dev_id);
	if (IS_ERR(task)) {
		ret = PTR_ERR(task);
		goto err_sock;
	}

	dev->thread.task = task;

	return 0;

err_sock:
	for (j = i-1 ; 0 <= j ; j--)
		release_socket(dev, j + 1);
	synchronize_net();

	vfree(dev->thread.recv_buffer);
	dev->thread.recv_buffer = NULL;

err_recv_vmalloc:

	vfree(dev->thread.send_buffer);
	dev->thread.send_buffer = NULL;

err_send_vmalloc:

	return ret;
}


/* The link comes up, and events with it, only after the device is registered */
void pib_start_kthread(struct pib_dev *dev)
{
	wake_up_process(dev->thread.task);
}


void pib_release_kthread(struct pib_dev *dev)
{
	int i;

	if (dev->thread.task) {
		set_bit(PIB_THREAD_STOP, &dev->thread.flags);
		complete(&dev->thread.completion);
		/* flush_kthread_worker(worker); */
		kthread_stop(dev->thread.task);
		dev->thread.task = NULL;
	}

	for (i=dev->ib_dev.phys_port_cnt - 1 ; 0 <= i  ; i--)
		release_socket(dev, i + 1);

	/* A callback of the sockets may still run */
	synchronize_net();

	vfree(dev->thread.recv_buffer);
	dev->thread.recv_buffer = NULL;

	vfree(dev->thread.send_buffer);
	dev->thread.send_buffer = NULL;
}


static int create_socket(struct pib_dev *dev, u8 port_num)
{
	int ret;
	int rcvbuf_size, sndbuf_size;
	struct socket *socket;
	struct sockaddr_in sockaddr_in;
	struct sockaddr_in *sockaddr_in_p;

	ret = sock_create_kern(&init_net, AF_INET, SOCK_DGRAM, IPPROTO_UDP, &socket);
	if (ret < 0)
		return ret;

	/* sk_change_net(sock->sk, net); */

	lock_sock(socket->sk);
	/*
	 * The fragments of a packet and the small packets after it have to be one flow to the queue of the network card, or
	 * the small ones pass it. So all have this for their hash.
	 */
	sk_set_txhash(socket->sk);
	socket->sk->sk_user_data  = dev;
	socket->sk->sk_data_ready = sock_data_ready_callback;

	socket->sk->sk_userlocks |= (SOCK_RCVBUF_LOCK | SOCK_SNDBUF_LOCK);

	sndbuf_size = max_t(u32, send_buffer_size, SOCK_MIN_SNDBUF);
	rcvbuf_size = max_t(u32, recv_buffer_size, SOCK_MIN_RCVBUF);
	socket->sk->sk_sndbuf     = max_t(u32, socket->sk->sk_sndbuf, sndbuf_size);
	socket->sk->sk_rcvbuf     = max_t(u32, socket->sk->sk_rcvbuf, rcvbuf_size);

	release_sock(socket->sk);

	memset(&sockaddr_in, 0, sizeof(sockaddr_in));

	sockaddr_in.sin_family      = AF_INET;
	sockaddr_in.sin_addr.s_addr = htonl(INADDR_ANY);

	ret = kernel_bind(socket, (PIB_BIND_ADDR *)&sockaddr_in, sizeof(sockaddr_in));
	if (ret < 0) {
		pr_err("pib: kernel_bind: ret=%d\n", ret);
		goto err_sock;
	}

	/* get the port number that is automatically allocated by kernel_bind() */

	ret = kernel_getsockname(socket,(struct sockaddr *)&sockaddr_in);
	if (ret < 0) {
		pr_err("pib: kernel_getsockname: ret=%d\n", ret);
		goto err_sock;
	}

	dev->ports[port_num - 1].socket = socket;

	/* register lid_table */
	sockaddr_in_p  = kzalloc(sizeof(struct sockaddr_in), GFP_KERNEL);
	if (!sockaddr_in_p) {
		dev->ports[port_num - 1].socket = NULL;
		ret = -ENOMEM;
		goto err_sock;
	}

	sockaddr_in_p->sin_family	= AF_INET;
	sockaddr_in_p->sin_addr.s_addr	= htonl(INADDR_LOOPBACK);
	sockaddr_in_p->sin_port		= sockaddr_in.sin_port;

	dev->ports[port_num - 1].sockaddr	= (struct sockaddr *)sockaddr_in_p;

	return 0;

err_sock:
	sock_release(socket);

	return ret;
}


static void release_socket(struct pib_dev *dev, u8 port_num)
{
	struct socket *socket = dev->ports[port_num - 1].socket;

	if (socket) {
		lock_sock(socket->sk);
		WRITE_ONCE(socket->sk->sk_user_data, NULL);
		release_sock(socket->sk);
	}

	if (dev->ports[port_num - 1].sockaddr) {
		kfree(dev->ports[port_num - 1].sockaddr);
		dev->ports[port_num - 1].sockaddr = NULL;
	}

	if (dev->ports[port_num - 1].socket) {
		sock_release(dev->ports[port_num - 1].socket);
		dev->ports[port_num - 1].socket = NULL;
	}
}


static int kthread_routine(void *data)
{
	int nice = INT_MIN;
	struct pib_dev *dev;
	u8 i, phys_port_cnt;

	dev = (struct pib_dev *)data;

	BUG_ON(!dev);

	phys_port_cnt = dev->ib_dev.phys_port_cnt;

#if 0
	/* Hibernation / freezing of the SRPT kernel thread is not supported. */
	current->flags |= PF_NOFREEZE;
#endif

	for (i=0 ; i < phys_port_cnt ; i++)
		connect_pibnetd(dev, i + 1);

	while (!kthread_should_stop()) {
		unsigned long flags;
		unsigned long timeout = HZ;

		/* nice の設定に変更があった場合 */
		if (nice != pib_nice) {
			nice = pib_nice;
			if ((-20 <= nice) && (nice <= 19))
				set_user_nice(current, nice);
			else {
				pr_err("pib: nice parameter is out of range: %d\n", nice);
				set_user_nice(current, PIB_DEFAULT_NICE);
			}
		}

		/* 停止時間を計算。ただし1 秒以上は停止させない */
		spin_lock_irqsave(&dev->qp_sched.lock, flags);
		if (time_after(dev->qp_sched.wakeup_time, jiffies))
			timeout = dev->qp_sched.wakeup_time - jiffies;
		else if (!RB_EMPTY_ROOT(&dev->qp_sched.rb_root))
			timeout = 0; /* due by now */
		if (HZ < timeout)
			timeout = HZ;
		spin_unlock_irqrestore(&dev->qp_sched.lock, flags);

		wait_for_completion_interruptible_timeout(&dev->thread.completion, timeout);
		reinit_completion(&dev->thread.completion);

		while (READ_ONCE(dev->thread.flags) && !kthread_should_stop()) {
			cond_resched();
			kthread_routine_iteration(dev);
		}

		process_on_qp_scheduler(dev);
		cond_resched();
	}

	for (i=0 ; i < phys_port_cnt ; i++)
		disconnect_pibnetd(dev, i + 1);

	return 0;
}


static void kthread_routine_iteration(struct pib_dev *dev)
{
	if (test_and_clear_bit(PIB_THREAD_STOP, &dev->thread.flags))
		return;

	if (test_and_clear_bit(PIB_THREAD_WQ_SCHEDULE, &dev->thread.flags)) {
		process_on_wq_scheduler(dev);
		return;
	}

	if (test_and_clear_bit(PIB_THREAD_READY_TO_RECV, &dev->thread.flags)) {
		int i, n;
		for (i=0 ; i < dev->ib_dev.phys_port_cnt ; i++) {
			for (n=0 ; n < PIB_MAX_CONTIG_RECV ; n++) {
				int size = receive_packet(dev, i + 1);

				if (size < 0)
					break;
				if (size > 0)
					process_incoming_message(dev, i + 1,
								 dev->thread.recv_buffer,
								 dev->thread.recv_size);
			}
			if (n == PIB_MAX_CONTIG_RECV)
				set_bit(PIB_THREAD_READY_TO_RECV, &dev->thread.flags);
		}
		clear_bit(PIB_THREAD_QP_SCHEDULE, &dev->thread.flags);
		process_on_qp_scheduler(dev);
		return;
	}

	if (test_and_clear_bit(PIB_THREAD_QP_SCHEDULE, &dev->thread.flags)) {
		process_on_qp_scheduler(dev);
		return;
	}
}


static void process_on_qp_scheduler(struct pib_dev *dev)
{
	int ret;
	unsigned long now;
	unsigned long flags;
	struct pib_qp *qp;
	struct pib_send_wqe *send_wqe;

restart:
	now = jiffies;

	spin_lock_irqsave(&dev->lock, flags);

	qp = pib_util_get_first_scheduling_qp(dev);
	if (!qp) {
		spin_unlock_irqrestore(&dev->lock, flags);
		return;
	}

	/* @notice ロックの入れ子関係を一部崩している */
	pib_spin_lock(&qp->lock);
	spin_unlock(&dev->lock);

	/* Responder: generating acknowledge packets */
	if (qp->qp_type == IB_QPT_RC)
		if (pib_generate_rc_qp_acknowledge(dev, qp) == 1)
			goto done;

	/* Requester: generating request packets */
	if ((qp->state != IB_QPS_RTS) && (qp->state != IB_QPS_SQD))
		goto done;

	send_wqe = pib_oldest_unacked(qp);
	if (!send_wqe)
		goto first_sending_wsqe;

	/*
	 *  Waiting list の先頭の Send WQE が再送時刻に達していれば
	 *  waiting list から sending list へ戻して再送信を促す。
	 */
	if (time_after(send_wqe->processing.local_ack_time, now))
		goto first_sending_wsqe;

	pib_trace_retry(dev, qp->ib_qp_attr.port_num, send_wqe);

	send_wqe->processing.retry_cnt--;
	send_wqe->processing.local_ack_time = now + PIB_SCHED_TIMEOUT;

	dev->perf.local_ack_timeout++;

	pib_rewind_requests(qp);

first_sending_wsqe:
	if (list_empty(&qp->requester.sending_swqe_head)) {
		/* sending list が空になったら新しい SWQE を取り出す */
		if (process_new_send_wr(qp))
			goto first_sending_wsqe;
		else
			goto done;
	}

	send_wqe = list_first_entry(&qp->requester.sending_swqe_head, struct pib_send_wqe, list);

	/*
	 *  Sending list の先頭の Send WQE がエラーだが、waiting list が
	 *  残っている場合、waiting list から空になるまで送信は再開しない。
	 */
	if (send_wqe->processing.status != IB_WC_SUCCESS)
		if (!list_empty(&qp->requester.waiting_swqe_head))
			goto done;

	/*
	 *  SEND & RDMA WRITE が連続送信の制限に引掛る場合は、一時停止
	 */
	if (PIB_MAX_CONTIG_REQUESTS < qp->requester.nr_contig_requests)
		goto done;

	/*
	 *  RNR NAK タイムアウト時刻の判定
	 */
	if (time_after(send_wqe->processing.schedule_time, now))
		goto done;

	send_wqe->processing.schedule_time = now;

	ret = process_send_wr(dev, qp, send_wqe);
			
	switch (send_wqe->processing.list_type) {

	case PIB_SWQE_FREE:
		/* list からは外されている */
		pib_util_free_send_wqe(qp, send_wqe);
		break;

	case PIB_SWQE_SENDING:
		/* no change */
		break;

	case PIB_SWQE_WAITING:
		list_del_init(&send_wqe->list);
		list_add_tail(&send_wqe->list, &qp->requester.waiting_swqe_head);
		qp->requester.nr_sending_swqe--;
		qp->requester.nr_waiting_swqe++;
		break;

	default:
		BUG();
	}

done:
	pib_util_reschedule_qp(qp); /* 必要の応じてスケジューラから抜くために呼び出す */

	pib_spin_unlock_irqrestore(&qp->lock, flags);

	if (dev->thread.ready_to_send)
		process_sendmsg(dev);

	if (dev->thread.flags & ((1U << PIB_THREAD_QP_SCHEDULE) - 1))
		return;

	spin_lock_irqsave(&dev->qp_sched.lock, flags);
	if (time_after(dev->qp_sched.wakeup_time, jiffies)) {
		spin_unlock_irqrestore(&dev->qp_sched.lock, flags);
		return;
	}
	spin_unlock_irqrestore(&dev->qp_sched.lock, flags);

	cond_resched();

	goto restart;
}


static int process_new_send_wr(struct pib_qp *qp)
{
	struct pib_send_wqe *send_wqe;
	u32 num_packets;
	unsigned long now;

	if (qp->state != IB_QPS_RTS)
		return 0;

	if (list_empty(&qp->requester.submitted_swqe_head))
		return 0;

	send_wqe = list_first_entry(&qp->requester.submitted_swqe_head, struct pib_send_wqe, list);

	if (send_wqe->send_flags & IB_SEND_FENCE)
	{
		/*
		 * A work request with the fence attribute set shall block
		 * until all prior RDMA READ and Atomic WRs have completed.
		 */
		if (0 < qp->requester.nr_rd_atomic)
			return 0;
	}

	if (pib_is_wr_opcode_rd_atomic(send_wqe->opcode)) {
		if (qp->requester.max_rd_atomic <= qp->requester.nr_rd_atomic)
			return 0;
		qp->requester.nr_rd_atomic++;
	}

	list_del_init(&send_wqe->list);
	list_add_tail(&send_wqe->list, &qp->requester.sending_swqe_head);
	qp->requester.nr_submitted_swqe--;
	qp->requester.nr_sending_swqe++;

	send_wqe->processing.list_type = PIB_SWQE_SENDING;

	/*
	 *  Set expected PSN for SQ and etc.
	 */
	now = jiffies;

	num_packets = pib_get_num_of_packets(qp, send_wqe->total_length);

	send_wqe->processing.based_psn     = qp->requester.expected_psn;
	send_wqe->processing.expected_psn  = qp->requester.expected_psn + num_packets;

	send_wqe->processing.all_packets   = num_packets;
	send_wqe->processing.ack_packets   = 0;
	send_wqe->processing.sent_packets  = 0;

	qp->requester.expected_psn        += num_packets;

	send_wqe->processing.schedule_time = now;
	send_wqe->processing.local_ack_time = now + PIB_SCHED_TIMEOUT;

	send_wqe->processing.retry_cnt     = qp->ib_qp_attr.retry_cnt;
	send_wqe->processing.rnr_retry     = qp->ib_qp_attr.rnr_retry;

	return 1;
}


/*
 *  state は RTS
 *
 *  Lock: qp
 */
static int process_send_wr(struct pib_dev *dev, struct pib_qp *qp, struct pib_send_wqe *send_wqe)
{
	enum ib_wr_opcode opcode;
	enum ib_wc_status status;

	BUG_ON(send_wqe->processing.list_type != PIB_SWQE_SENDING);

	status = send_wqe->processing.status;
	opcode = send_wqe->opcode;

	/* 処理中にエラーになったが前方の SEND WR が処理完了するまで遅延していた */
	if (status != IB_WC_SUCCESS)
		goto completion_error;

	switch (qp->qp_type) {

	case IB_QPT_RC:
		return pib_process_rc_qp_request(dev, qp, send_wqe);

	case IB_QPT_UD:
	case IB_QPT_GSI:
	case IB_QPT_SMI:
		return pib_process_ud_qp_request(dev, qp, send_wqe);

	default:
		BUG();
	}

completion_error:
	pib_util_insert_wc_error(qp->send_cq, qp, send_wqe->wr_id,
				 status, pib_convert_wr_opcode_to_wc_opcode(send_wqe->opcode));

	list_del_init(&send_wqe->list);
	qp->requester.nr_sending_swqe--;
	send_wqe->processing.list_type = PIB_SWQE_FREE;

	switch (qp->qp_type) {
	case IB_QPT_RC:
		qp->state = IB_QPS_ERR;
		pib_util_flush_qp(qp, 0);
		break;

	case IB_QPT_UD:
	case IB_QPT_GSI:
	case IB_QPT_SMI:
		qp->state = IB_QPS_SQE;
		pib_util_flush_qp(qp, 1);
		break;

	default:
		BUG();
	}

	return -1;
}


/* From the switch, or from the port itself: anybody on the machine can send to its socket */
static bool is_from_switch(const struct pib_port *port, const struct sockaddr_in *from)
{
	const struct sockaddr_in *netd = (const struct sockaddr_in *)pib_netd_sockaddr;
	const struct sockaddr_in *self = (const struct sockaddr_in *)port->sockaddr;

	return (from->sin_addr.s_addr == netd->sin_addr.s_addr && from->sin_port == netd->sin_port) ||
		(from->sin_addr.s_addr == self->sin_addr.s_addr && from->sin_port == self->sin_port);
}


/* Gives the size of what came, 0 if it is to be dropped, or an error if there is no more */
static int receive_packet(struct pib_dev *dev, u8 port_num)
{
	int ret;
	struct sockaddr_in from = {};
	struct msghdr msghdr = {.msg_flags = MSG_DONTWAIT | MSG_NOSIGNAL, .msg_name = &from};
	struct kvec iov;
	struct pib_port *port;

	iov.iov_base = dev->thread.recv_buffer;
	iov.iov_len  = PIB_PACKET_BUFFER;

	port = &dev->ports[port_num - 1];

	ret = kernel_recvmsg(port->socket, &msghdr,
			     &iov, 1, iov.iov_len, msghdr.msg_flags);

	if (ret < 0) {
		if (ret == -EINTR)
			set_bit(PIB_THREAD_READY_TO_RECV, &dev->thread.flags);
		return ret;
	}

	if (msghdr.msg_namelen != sizeof(from) || !is_from_switch(port, &from)) {
		port->perf.rcv_errors++;
		return 0;
	}

	dev->thread.recv_size = ret;
	
	return ret;
}


static void process_incoming_message(struct pib_dev *dev, u8 port_num, void *buffer, int packet_size)
{
	int size;
	struct pib_port *port;
	struct pib_packet_lrh *lrh;
	struct ib_grh         *grh;
	struct pib_packet_bth *bth;
	struct pib_wire wire;
	u32 dest_qp_num;
	u16 slid, dlid;

	port = &dev->ports[port_num - 1];

	switch (pib_wire_parse(buffer, packet_size, &wire)) {
	case PIB_WIRE_LINK:
		process_raw_packet(dev, port_num, wire.payload, wire.size);
		return;
	case PIB_WIRE_IBA:
		break;
	case PIB_WIRE_FOREIGN:
		/* once, as there is one switch */
		pr_warn_once("pib: datagrams are dropped, as the switch has another version of the format\n");
		port->perf.rcv_errors++;
		return;
	default:
		pib_debug("pib: drop broken packet(size=%d)\n", packet_size);
		port->perf.rcv_errors++;
		return;
	}

	port->perf.rcv_packets++;
	port->perf.rcv_data += packet_size - sizeof(union pib_packet_footer);

	lrh    = wire.lrh;
	grh    = wire.grh;
	bth    = wire.bth;
	buffer = wire.payload;
	size   = wire.size;

	slid	    = be16_to_cpu(lrh->slid);	
	dlid        = be16_to_cpu(lrh->dlid);
	dest_qp_num = be32_to_cpu(bth->destQP) & PIB_QPN_MASK;

	switch (port->ib_port_attr.state) {
	case IB_PORT_INIT:
	case IB_PORT_ARMED:
		/* The link layer can only receive SMP. */
		if (dest_qp_num != PIB_QP0)
			goto silently_drop;
		break;
	case IB_PORT_ACTIVE:
		/* The link layer can transmit all packet types. */
		break;
	default:
		/* The physical link is not up or error */
		goto silently_drop;
	}

	pib_trace_recv(dev, port_num,
		       bth->OpCode, be32_to_cpu(bth->psn) & PIB_PSN_MASK, packet_size,
		       slid, dlid, dest_qp_num);

	if ((dest_qp_num == PIB_QP0) || (dlid < PIB_MCAST_LID_BASE)) {
		/* Unicast */
		process_incoming_message_per_qp(dev, port_num, dlid, dest_qp_num,
						lrh, grh, bth, buffer, size);
	} else {
		/* Multicast */
		int i, max;
		struct pib_packet_deth *deth;
		u16 port_lid, slid;
		u32 src_qp_num;
		struct pib_mcast_link *mcast_link;
		u32 qp_nums[PIB_MCAST_QP_ATTACH];
		unsigned long flags;

		if ((bth->OpCode != IB_OPCODE_UD_SEND_ONLY) && 
		    (bth->OpCode != IB_OPCODE_UD_SEND_ONLY_WITH_IMMEDIATE)) {
			pib_debug("pib: drop packet: \n");
			goto silently_drop;
		}

		if (size < sizeof(struct pib_packet_deth))
			goto silently_drop;

		deth = (struct pib_packet_deth*)buffer;

		src_qp_num = be32_to_cpu(deth->srcQP) & PIB_QPN_MASK;

		spin_lock_irqsave(&dev->lock, flags);
		i=0;
		list_for_each_entry(mcast_link, &dev->mcast_table[dlid - PIB_MCAST_LID_BASE], lid_list) {
			if (i == PIB_MCAST_QP_ATTACH)
				break;
			qp_nums[i] = mcast_link->qp_num;
			i++;
		}
		spin_unlock_irqrestore(&dev->lock, flags);

		max = i;

		port_lid = port->ib_port_attr.lid;
		slid     = be16_to_cpu(lrh->slid);

		/* 
		 * マルチキャストパケットを届ける QP は複数かもしれない。
		 * ただし送信した QP 自身は受け取らない。
		 */
		for (i=0 ; i<max ; i++) {
			if ((port_lid == slid) && (src_qp_num == qp_nums[i]))
				continue;

			pib_debug("pib: MC packet qp_num=0x%06x\n", qp_nums[i]);
			process_incoming_message_per_qp(dev, port_num, dlid, qp_nums[i],
							lrh, grh, bth, buffer, size);

			cond_resched();
		}
	}

silently_drop:
	return;
}


static void process_incoming_message_per_qp(struct pib_dev *dev, u8 port_num, u16 dlid, u32 dest_qp_num, struct pib_packet_lrh *lrh, struct ib_grh *grh, struct pib_packet_bth *bth, void *buffer, int size)
{
	struct pib_port *port;
	unsigned long flags;
	struct pib_qp *qp;

	port = &dev->ports[port_num - 1];

	spin_lock_irqsave(&dev->lock, flags);

	switch (dest_qp_num) {

	case PIB_QP0:
	case PIB_QP1:
		qp = port->qp_info[dest_qp_num];
		break;

	case IB_MULTICAST_QPN: /* and an address of one card */
		qp = NULL;
		break;

	default:
		qp = pib_util_find_qp(dev, dest_qp_num);
		break;
	}

	if (qp == NULL) {
		port->ib_port_attr.qkey_viol_cntr++;
		spin_unlock_irqrestore(&dev->lock, flags);
		pib_debug("pib: drop packet: not found qp (qpn=0x%06x)\n", dest_qp_num);
		goto silently_drop;
	}

	/* LRH: check port LID and DLID of incoming packet */
	if ((dest_qp_num == PIB_QP0) && pib_is_permissive_lid(dlid))
		;
	else if (!pib_is_unicast_lid(dlid))
		;
	else if (dlid != port->ib_port_attr.lid) {
		spin_unlock_irqrestore(&dev->lock, flags);
		pib_debug("pib: drop packet: differ packet's dlid from port lid (0x%04x, 0x%04x)\n",
			  dlid, dev->ports[port_num - 1].ib_port_attr.lid);
		goto silently_drop;
	}

	/* Check P_Key */ 
	if (dest_qp_num == PIB_QP0) {
		/* C9-41: In the destination QP is QP0, the P_Key shall not
		   be checkd. */
	} else if (dest_qp_num == PIB_QP1) {
		/* C9-42: In the destination QP is QP1, the P_Key shall be
		   compared to the set of P_Keys associated with the port. */
		int i;
		for (i=0 ; i<PIB_PKEY_TABLE_LEN ; i++)
			if (pib_pkey_match(port->pkey_table[i], bth->pkey)) {
				dev->thread.pkey_index = i;
				goto pass_pkey_checking;
			}
		goto wrong_pkey;
	} else {
		/* C9-43: */
		dev->thread.pkey_index = qp->ib_qp_attr.pkey_index;
		if (!pib_pkey_match(port->pkey_table[qp->ib_qp_attr.pkey_index], bth->pkey))
			goto wrong_pkey;
	}
pass_pkey_checking:

	/* @notice ロックの入れ子関係を一部崩している */
	pib_spin_lock(&qp->lock);
	spin_unlock(&dev->lock);

	switch (qp->qp_type) {

	case IB_QPT_RC:
		pib_receive_rc_qp_incoming_message(dev, port_num, qp, lrh, grh, bth, buffer, size);
		break;

	case IB_QPT_UD:
	case IB_QPT_GSI:
	case IB_QPT_SMI:
		pib_receive_ud_qp_incoming_message(dev, port_num, qp, lrh, grh, bth, buffer, size);
		break;

	default:
		BUG();
	}

	pib_util_reschedule_qp(qp);	

	pib_spin_unlock_irqrestore(&qp->lock, flags);

	if (dev->thread.ready_to_send)
		process_sendmsg(dev);

silently_drop:

	return;

wrong_pkey:
	port->ib_port_attr.bad_pkey_cntr++;
	spin_unlock_irqrestore(&dev->lock, flags);
}


/******************************************************************************/
/* Raw Packet                                                                 */
/******************************************************************************/

static void connect_pibnetd(struct pib_dev *dev, u8 port_num)
{
	struct pib_port *port;

	port = &dev->ports[port_num-1];
	pib_link_asks(&port->link.watch);
	send_raw_packet_to_pibnetd(dev, port_num, false);
	pib_queue_delayed_work(dev, &port->link.work, HZ);
}


static void disconnect_pibnetd(struct pib_dev *dev, u8 port_num)
{
	struct pib_port *port;

	port = &dev->ports[port_num-1];

	send_raw_packet_to_pibnetd(dev, port_num, true);

	port->is_connected = false;
	port->ib_port_attr.phys_state = PIB_PHYS_PORT_POLLING;
	port->ib_port_attr.state      = IB_PORT_DOWN;
}


static void send_raw_packet_to_pibnetd(struct pib_dev *dev, u8 port_num, bool disconnect)
{
	pib_wire_link(dev->thread.send_buffer, disconnect ? PIB_LINK_CMD_DISCONNECT : PIB_LINK_CMD_CONNECT);

	dev->thread.port_num	  = port_num;
	dev->thread.src_qp_num	  = PIB_LINK_QP;
	dev->thread.slid	  = PIB_LID_PERMISSIVE;
	dev->thread.dlid	  = PIB_LID_PERMISSIVE;
	dev->thread.ready_to_send = 1;

	process_sendmsg(dev);
}


static void link_changed(struct pib_dev *dev, u8 port_num, bool up)
{
	struct pib_port *port = &dev->ports[port_num-1];
	struct ib_event event = {
		.device		  = &dev->ib_dev,
		.element.port_num = port_num,
		.event		  = IB_EVENT_PORT_ERR,
	};
	enum ib_port_state old_state;
	unsigned long flags;

	spin_lock_irqsave(&dev->lock, flags);
	old_state = port->ib_port_attr.state;
	if (up == port->is_connected) {
		spin_unlock_irqrestore(&dev->lock, flags);
		return;
	}
	port->is_connected = up;
	port->ib_port_attr.phys_state = up ? PIB_PHYS_PORT_LINK_UP : PIB_PHYS_PORT_POLLING;
	port->ib_port_attr.state      = up ? IB_PORT_INIT : IB_PORT_DOWN;
	if (!up)
		port->perf.link_downed_counter++;
	spin_unlock_irqrestore(&dev->lock, flags);

	pr_info_ratelimited("pib: %s port %u: link %s\n", dev_name(&dev->ib_dev.dev), port_num, up ? "up" : "down");

	if (old_state == IB_PORT_ACTIVE)
		ib_dispatch_event(&event);

	/* look again until the switch answers */
	if (!up)
		pib_queue_delayed_work(dev, &port->link.work, HZ);
}


static void process_raw_packet(struct pib_dev *dev, u8 port_num, void *buffer, int size)
{
	struct pib_packet_link *link;

	if (size == sizeof(*link)) {
		link = buffer;
		switch (be32_to_cpu(link->cmd)) {
		case PIB_LINK_CMD_CONNECT_ACK:
			pib_link_acked(&dev->ports[port_num - 1].link.watch, jiffies);
			link_changed(dev, port_num, true);
			break;
		case PIB_LINK_CMD_DISCONNECT_ACK:
		case PIB_LINK_SHUTDOWN:
			link_changed(dev, port_num, false);
			break;
		default:
			break;
		}
	}
}


void pib_netd_comm_handler(struct pib_work_struct *work)
{
	struct pib_dev *dev = work->dev;
	struct pib_port *port = work->data;

	/* A switch that is silent is gone, or has lost the way to this card. The link stays as it is. */
	if (port->ib_port_attr.state == IB_PORT_DOWN || pib_link_is_lost(&port->link.watch, jiffies, HZ))
		/* 再設定 */
		connect_pibnetd(dev, port->port_num);
	else
		pib_queue_delayed_work(dev, &port->link.work, HZ);
}


/******************************************************************************/
/*                                                                            */
/******************************************************************************/

void pib_util_reschedule_qp(struct pib_qp *qp)
{
	struct pib_dev *dev;
	unsigned long flags;
	unsigned long now, schedule_time;
	struct pib_send_wqe *send_wqe;
	struct rb_node **link;
	struct rb_node *parent = NULL;
	struct rb_node *rb_node;

	dev = to_pdev(qp->ib_qp.device);

	/************************************************************/
	/* Red/Black tree からの取り外し                            */
	/************************************************************/

	spin_lock_irqsave(&dev->qp_sched.lock, flags);
	if (qp->sched.on) {
		qp->sched.on = 0;
		rb_erase(&qp->sched.rb_node, &dev->qp_sched.rb_root);
	}
	spin_unlock_irqrestore(&dev->qp_sched.lock, flags);

	/************************************************************/
	/* 再計算                                                   */
	/************************************************************/
	now = jiffies;
	schedule_time = now + PIB_SCHED_TIMEOUT;

	/* In the error state what is left is the refusal that the other side has to see */
	if ((qp->qp_type == IB_QPT_RC) && (pib_is_recv_ok(qp->state) || (qp->state == IB_QPS_ERR)))
		if (!list_empty(&qp->responder.ack_head) &&
		    ((qp->responder.nr_contig_read_acks <= PIB_MAX_CONTIG_READ_ACKS) ||
		     (list_first_entry(&qp->responder.ack_head, struct pib_ack, list)->type != PIB_ACK_RMDA_READ))) {
			schedule_time = now;
			goto skip;
		}

	if ((qp->state != IB_QPS_RTS) && (qp->state != IB_QPS_SQD))
		return;

	send_wqe = pib_oldest_unacked(qp);
	if (send_wqe && time_before(send_wqe->processing.local_ack_time, schedule_time))
		schedule_time = send_wqe->processing.local_ack_time;

	if (!list_empty(&qp->requester.sending_swqe_head)) {
		send_wqe = list_first_entry(&qp->requester.sending_swqe_head, struct pib_send_wqe, list);

		if (send_wqe->processing.status != IB_WC_SUCCESS)
			if (!list_empty(&qp->requester.waiting_swqe_head))
				goto skip;

		if (PIB_MAX_CONTIG_REQUESTS < qp->requester.nr_contig_requests)
			goto skip;

		if (time_before(send_wqe->processing.schedule_time, schedule_time))
			schedule_time = send_wqe->processing.schedule_time;

		/* What was posted later has to wait for this one */
		goto skip;
	}

	if ((qp->state == IB_QPS_RTS) && !list_empty(&qp->requester.submitted_swqe_head)) {
		send_wqe = list_first_entry(&qp->requester.submitted_swqe_head, struct pib_send_wqe, list);

		if (pib_is_wr_opcode_rd_atomic(send_wqe->opcode))
			if (qp->requester.max_rd_atomic <= qp->requester.nr_rd_atomic)
				goto skip;

		if ((send_wqe->send_flags & IB_SEND_FENCE) && (0 < qp->requester.nr_rd_atomic))
			goto skip;

		schedule_time = now;
	}

skip:
	if (schedule_time == now + PIB_SCHED_TIMEOUT)
		return;

	qp->sched.time = schedule_time;
	qp->sched.tid  = dev->qp_sched.master_tid++;

	/************************************************************/
	/* Red/Black tree への登録                                  */
	/************************************************************/
	spin_lock_irqsave(&dev->qp_sched.lock, flags);
	link = &dev->qp_sched.rb_root.rb_node;
	while (*link) {
		int cond;
		struct pib_qp *qp_tmp;

		parent = *link;
		qp_tmp = rb_entry(parent, struct pib_qp, sched.rb_node);

		if (qp_tmp->sched.time != schedule_time)
			cond = time_after(qp_tmp->sched.time, schedule_time);
		else
			cond = ((long)(qp_tmp->sched.tid - qp->sched.tid) > 0);

		if (cond)
			link = &parent->rb_left;
		else
			link = &parent->rb_right;
	}
	rb_link_node(&qp->sched.rb_node, parent, link);
	rb_insert_color(&qp->sched.rb_node, &dev->qp_sched.rb_root);
	qp->sched.on = 1;

	/* calculate the most early time  */
	rb_node = rb_first(&dev->qp_sched.rb_root);
	BUG_ON(rb_node == NULL);
	qp = rb_entry(rb_node, struct pib_qp, sched.rb_node);
	dev->qp_sched.wakeup_time = qp->sched.time;

	spin_unlock_irqrestore(&dev->qp_sched.lock, flags);

	if (time_before_eq(dev->qp_sched.wakeup_time, now))
		set_bit(PIB_THREAD_QP_SCHEDULE, &dev->thread.flags);
}


struct pib_qp *pib_util_get_first_scheduling_qp(struct pib_dev *dev)
{
	unsigned long flags;
	struct rb_node *rb_node;
	struct pib_qp *qp = NULL;

	spin_lock_irqsave(&dev->qp_sched.lock, flags);

	rb_node = rb_first(&dev->qp_sched.rb_root);

	if (rb_node == NULL)
		goto done;

	qp = rb_entry(rb_node, struct pib_qp, sched.rb_node);
done:

	spin_unlock_irqrestore(&dev->qp_sched.lock, flags);

	return qp;
}

/******************************************************************************/
/*                                                                            */
/******************************************************************************/

static void process_on_wq_scheduler(struct pib_dev *dev)
{
	unsigned long flags;
	struct pib_work_struct *work;

retry:
	spin_lock_irqsave(&dev->lock, flags);
	spin_lock(&dev->wq_sched.lock);

	if (list_empty(&dev->wq_sched.head)) {
		spin_unlock(&dev->wq_sched.lock);
		spin_unlock_irqrestore(&dev->lock, flags);
		return;
	}

	work = list_first_entry(&dev->wq_sched.head, struct pib_work_struct, entry);
	list_del_init(&work->entry);
	spin_unlock(&dev->wq_sched.lock);

	/* This one sends, and may sleep */
	if (work->func == pib_netd_comm_handler) {
		spin_unlock_irqrestore(&dev->lock, flags);
		work->func(work);
		goto retry;
	}

	work->func(work);

	spin_unlock_irqrestore(&dev->lock, flags);

	goto retry;
}


void pib_queue_work(struct pib_dev *dev, struct pib_work_struct *work)
{
	unsigned long flags;

	spin_lock_irqsave(&dev->wq_sched.lock, flags);
	list_move_tail(&work->entry, &dev->wq_sched.head);
	spin_unlock_irqrestore(&dev->wq_sched.lock, flags);

	set_bit(PIB_THREAD_WQ_SCHEDULE, &dev->thread.flags);
	complete(&dev->thread.completion);
}


void pib_queue_delayed_work(struct pib_dev *dev, struct pib_work_struct *work, unsigned long delay)
{
	unsigned long flags;

	spin_lock_irqsave(&dev->wq_sched.lock, flags);
	list_move_tail(&work->entry, &dev->wq_sched.timer_head);
	work->on_timer = true;
	mod_timer(&work->timer, jiffies + delay);
	spin_unlock_irqrestore(&dev->wq_sched.lock, flags);
}


void pib_cancel_work(struct pib_dev *dev, struct pib_work_struct *work)
{
	unsigned long flags;

	spin_lock_irqsave(&dev->wq_sched.lock, flags);
	list_del_init(&work->entry);
	spin_unlock_irqrestore(&dev->wq_sched.lock, flags);
}


/* Only the ports' link work has a timer. The thread, which starts it, has to be gone. */
void pib_stop_delayed_queue(struct pib_dev *dev)
{
	int i;

	for (i=0 ; i < dev->ib_dev.phys_port_cnt ; i++) {
		pib_timer_delete_sync(&dev->ports[i].link.work.timer);
		pib_cancel_work(dev, &dev->ports[i].link.work);
	}
}


/******************************************************************************/
/*                                                                            */
/******************************************************************************/
/* The buffer still has a packet of before where padding and ICRC are */
static void clear_padding(void *buffer, size_t size)
{
	struct pib_packet_lrh *lrh = buffer;
	struct pib_packet_bth *bth = buffer + sizeof(*lrh);
	size_t tail;

	switch (lrh->sl_rsv_lnh & 0x3) {
	case 0x3:
		bth = (void *)bth + sizeof(struct ib_grh);
		break;
	case 0x2:
		break;
	default:
		return;
	}

	tail = pib_packet_bth_get_padcnt(bth) + PIB_ICRC_SIZE;
	memset(buffer + size - tail, 0, tail);
}


static void process_sendmsg(struct pib_dev *dev)
{
	int ret;
	u8 port_num;
	u32 src_qp_num;
	u16 slid;
	u16 dlid;
	struct msghdr	msghdr;
	struct kvec	iov;
	struct pib_port *port;
	union pib_packet_footer *footer;
	size_t msg_size;

	port_num   = dev->thread.port_num;
	src_qp_num = dev->thread.src_qp_num;
	slid       = dev->thread.slid;
	dlid       = dev->thread.dlid;

	port = &dev->ports[port_num - 1];

	/* QP0 と LINK_QP 以外は SLID または DLID が 0 のパケットは投げない */
	if ((src_qp_num != PIB_QP0) && (src_qp_num != PIB_LINK_QP))
		if ((slid == 0) || (dlid == 0))
			goto done;

	switch (port->ib_port_attr.state) {
	case IB_PORT_DOWN:
		if (src_qp_num != PIB_LINK_QP)
			goto done;
		break;
	case IB_PORT_INIT:
	case IB_PORT_ARMED:
		/* The link layer can only transmit and receive SMP. */
		if ((src_qp_num != PIB_QP0) && (src_qp_num != PIB_LINK_QP))
			goto done;
		break;
	case IB_PORT_ACTIVE:
		/* The link layer can transmit and receive all packet types. */
		break;
	default:
		/* The physical link is not up or error */
		goto done;
	}

	/* 送信サイズを確定 */
	msg_size = pib_packet_lrh_get_pktlen(dev->thread.send_buffer) * 4;

	if ((0 == msg_size) || (PIB_PACKET_BUFFER < msg_size + sizeof(*footer))) {
		pr_err_ratelimited("pib: wrong length = %zu\n", msg_size);
		goto done;
	}

	clear_padding(dev->thread.send_buffer, msg_size);

	/* フッターとして VCRC が入る領域に Port GUID を入れる */
	footer = dev->thread.send_buffer + msg_size;
	footer->pib.port_guid = port->gid[0].global.interface_id;

	msg_size += sizeof(*footer);

	pib_trace_send(dev, port_num, msg_size);

	memset(&msghdr, 0, sizeof(msghdr));

	msghdr.msg_name    = pib_netd_sockaddr;
	msghdr.msg_namelen = pib_netd_socklen;

	iov.iov_base = dev->thread.send_buffer;
	iov.iov_len  = msg_size;

	ret = kernel_sendmsg(port->socket, &msghdr, &iov, 1, iov.iov_len);

	if (ret < 0) {
		/* Before the network is up a card asks each second, and that is no error */
		if (src_qp_num == PIB_LINK_QP)
			goto done;
		port->perf.xmit_discards++;
		if ((ret != -EINTR) && (ret != -EAGAIN))
			pr_err_ratelimited("pib: kernel_sendmsg (errno=%d)\n", ret);
		goto done;
	}

	if (src_qp_num == PIB_LINK_QP)
		goto done;

	port->perf.xmit_packets++;
	port->perf.xmit_data += msg_size - sizeof(*footer);

	if (pib_is_unicast_lid(dlid) || list_empty_careful(&dev->mcast_table[dlid - PIB_MCAST_LID_BASE]))
		goto done;

	/*
	 * マルチキャストの場合、同じ HCA に同一の multicast group の受け取りを
	 * する別の QP がある可能性があるので、loopback にも受信させる。
	 */
	msghdr.msg_name    = port->sockaddr;
	msghdr.msg_namelen = sizeof(struct sockaddr_in);

	kernel_sendmsg(port->socket, &msghdr, &iov, 1, iov.iov_len);

done:
	dev->thread.trace_id	  = 0;
	dev->thread.ready_to_send = 0;
}


/******************************************************************************/
/*                                                                            */
/******************************************************************************/

static void sock_data_ready_callback(struct sock *sk)
{
	struct pib_dev *dev = READ_ONCE(sk->sk_user_data);

	if (!dev)
		return;

	set_bit(PIB_THREAD_READY_TO_RECV, &dev->thread.flags);
	complete(&dev->thread.completion);
}


void pib_delayed_work_timeout(struct timer_list *timer)
{
	struct pib_work_struct *work = container_of(timer, struct pib_work_struct, timer);
	struct pib_dev *dev = work->dev;
	unsigned long flags;

	spin_lock_irqsave(&dev->wq_sched.lock, flags);
	work->on_timer = false;
	list_del_init(&work->entry);
	list_add_tail(&work->entry, &dev->wq_sched.head);
	spin_unlock_irqrestore(&dev->wq_sched.lock, flags);

	set_bit(PIB_THREAD_WQ_SCHEDULE, &dev->thread.flags);
	complete(&dev->thread.completion);
}
