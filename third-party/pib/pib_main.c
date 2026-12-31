/*
 * pib_main.c - Initialize & finalize routines
 *
 * Copyright (c) 2013-2016 Minoru NAKAMURA <nminoru@nminoru.jp>
 * Changed for cuckoo, 2026: README.md says what.
 *
 * This code is licenced under the GPL version 2 or BSD license.
 */
#include <linux/module.h>
#include <linux/init.h>
#include <linux/cpumask.h>
#include <linux/slab.h>
#include <linux/vmalloc.h>
#include <linux/errno.h>
#include <linux/netdevice.h>
#include <linux/inetdevice.h>
#include <linux/rtnetlink.h>
#include <linux/inet.h>
#include <linux/device.h>
#include <linux/utsname.h>
#include <rdma/ib_user_verbs.h>

#include "pib.h"
#include "pib_trace.h"


MODULE_AUTHOR("Minoru NAKAMURA");
MODULE_DESCRIPTION(PIB_DRIVER_DESCRIPTION);
MODULE_LICENSE("Dual BSD/GPL");
MODULE_VERSION(PIB_DRIVER_VERSION);


struct kmem_cache *pib_mr_cachep;
struct kmem_cache *pib_send_wqe_cachep;
struct kmem_cache *pib_recv_wqe_cachep;
struct kmem_cache *pib_ack_cachep;
struct kmem_cache *pib_cqe_cachep;
struct kmem_cache *pib_mcast_link_cachep;


struct sockaddr *pib_netd_sockaddr;
int pib_netd_socklen;
u64 pib_hca_guid_base;
struct pib_dev *pib_devs[PIB_MAX_HCA];


int pib_debug_level;
module_param_named(debug_level, pib_debug_level, int, 0644);
MODULE_PARM_DESC(debug_level, "Enable debug tracing if > 0");

static unsigned int pib_num_hca;
module_param_named(num_hca, pib_num_hca, uint, S_IRUGO);
MODULE_PARM_DESC(num_hca, "Number of pib HCAs (default: as many as name or guid gives, or 1)");

unsigned int pib_phys_port_cnt = 1;
module_param_named(phys_port_cnt, pib_phys_port_cnt, uint, S_IRUGO);
MODULE_PARM_DESC(phys_port_cnt, "Number of physical ports");

unsigned int pib_behavior;
module_param_named(behavior, pib_behavior, uint, 0644);
MODULE_PARM_DESC(behavior, "Bitmap of the `behavior' capabilities");

unsigned int pib_manner_warn;
module_param_named(manner_warn, pib_manner_warn, uint, 0644);
MODULE_PARM_DESC(manner_warn, "Bitmap of the `manner' capabilities to report as warnings");

unsigned int pib_manner_err;
module_param_named(manner_err, pib_manner_err, uint, 0644);
MODULE_PARM_DESC(manner_err, "Bitmap of the warning `manner' capabilities to report as errors");

static char *server_addr;
module_param_named(addr, server_addr, charp, S_IRUGO);
MODULE_PARM_DESC(addr, "pibnetd's IP address");

static u16 server_port = PIB_NETD_DEFAULT_PORT;
module_param_named(port, server_port, ushort, S_IRUGO);
MODULE_PARM_DESC(port, "pibnetd's port number");

/* These have one value for each HCA, by comma */

static char *name[PIB_MAX_HCA];
static unsigned int nr_name;
module_param_array(name, charp, &nr_name, S_IRUGO);
MODULE_PARM_DESC(name, "Names of the devices (default pib_0, ...)");

static char *guid[PIB_MAX_HCA];
static unsigned int nr_guid;
module_param_array(guid, charp, &nr_guid, S_IRUGO);
MODULE_PARM_DESC(guid, "Node GUIDs, 16 hex digits; a port's is the node's plus its number (default: by a network card's address)");

static char *type[PIB_MAX_HCA];
module_param_array(type, charp, NULL, S_IRUGO);
MODULE_PARM_DESC(type, "What hca_type says (default pib)");

static char *firmware[PIB_MAX_HCA];
module_param_array(firmware, charp, NULL, S_IRUGO);
MODULE_PARM_DESC(firmware, "What fw_ver says, as a.b.c (default 0.0.0)");

static char *revision[PIB_MAX_HCA];
module_param_array(revision, charp, NULL, S_IRUGO);
MODULE_PARM_DESC(revision, "What hw_rev says (default 0)");

static char *board[PIB_MAX_HCA];
module_param_array(board, charp, NULL, S_IRUGO);
MODULE_PARM_DESC(board, "What board_id says (default pib)");

static unsigned int rate[PIB_MAX_HCA];
module_param_array(rate, uint, NULL, S_IRUGO);
MODULE_PARM_DESC(rate, "What rate a port says it has: 10, 20, 40, 56, 100, 200 or 400 Gb/s (default 400); it is not kept to");

static struct device *pib_parent;	/* IPoIB, for one, reads its name */

/* By rate: LinkSpeedSupported and LinkSpeedExtSupported of PortInfo, and what the kernel calls the fastest of them */
static const struct pib_speed {
	unsigned int	rate;
	u8		supported;
	u8		ext_supported;
	u16		active;
} pib_speeds[] = {
	{  10, 1,  0, IB_SPEED_SDR },
	{  20, 3,  0, IB_SPEED_DDR },
	{  40, 7,  0, IB_SPEED_QDR },
	{  56, 7,  1, IB_SPEED_FDR },
	{ 100, 7,  3, IB_SPEED_EDR },
	{ 200, 7,  7, IB_SPEED_HDR },
	{ 400, 7, 15, IB_SPEED_NDR },
};


static const struct pib_speed *find_speed(unsigned int rate)
{
	int i;

	for (i=0 ; i<ARRAY_SIZE(pib_speeds) ; i++)
		if (pib_speeds[i].rate == rate)
			return &pib_speeds[i];

	return NULL;
}


static void get_dev_fw_str(struct ib_device *ibdev, char *str)
{
	strscpy(str, to_pdev(ibdev)->card.firmware, IB_FW_VERSION_NAME_MAX);
}


#define PIB_ATTR(_file, _member)								\
static ssize_t _file##_show(struct device *device, struct device_attribute *attr, char *buf)	\
{												\
	struct pib_dev *dev = rdma_device_to_drv_device(device, struct pib_dev, ib_dev);	\
												\
	return sysfs_emit(buf, "%s\n", dev->card._member);					\
}												\
static DEVICE_ATTR_RO(_file)

PIB_ATTR(hca_type, type);
PIB_ATTR(hw_rev, revision);
PIB_ATTR(board_id, board);

static struct attribute *pib_attributes[] = {
	&dev_attr_hca_type.attr,
	&dev_attr_hw_rev.attr,
	&dev_attr_board_id.attr,
	NULL
};

static const struct attribute_group pib_attr_group = {
	.attrs = pib_attributes,
};


static int query_device(struct ib_device *ibdev,
			struct ib_device_attr *props,
			struct ib_udata *udata)
{
	struct pib_dev *dev;
	unsigned long flags;

	if (!ibdev)
		return -EINVAL;

	dev = to_pdev(ibdev);

	pib_trace_api(dev, IB_USER_VERBS_CMD_QUERY_DEVICE, 0);
	
	spin_lock_irqsave(&dev->lock, flags);
	*props = dev->ib_dev_attr;
	spin_unlock_irqrestore(&dev->lock, flags);
	
	return 0;
}

static int pib_query_device(struct ib_device *ibdev, struct ib_device_attr *props, struct ib_udata *udata)
{
	return query_device(ibdev, props, udata);
}

static int query_port(struct pib_dev *dev, u8 port_num,
		      struct ib_port_attr *props)
{
	unsigned long flags;

	if (port_num < 1 || dev->ib_dev.phys_port_cnt < port_num)
		return -EINVAL;

	spin_lock_irqsave(&dev->lock, flags);
	*props = dev->ports[port_num - 1].ib_port_attr;
	spin_unlock_irqrestore(&dev->lock, flags);
	
	return 0;	
}

static int pib_query_port(struct ib_device *ibdev, u32 port_num,
			  struct ib_port_attr *props)
{
	struct pib_dev *dev;

	if (!ibdev)
		return -EINVAL;

	dev = to_pdev(ibdev);

	pib_trace_api(dev, IB_USER_VERBS_CMD_QUERY_PORT, port_num);

	return query_port(dev, port_num, props);
}

static int pib_get_port_immutable(struct ib_device *ibdev, u32 port_num,
				  struct ib_port_immutable *immutable)
{
	struct pib_dev *dev;
	struct ib_port_attr attr;
	int err;

	if (!ibdev)
		return -EINVAL;

	dev = to_pdev(ibdev);

	err = query_port(dev, port_num, &attr);
	if (err)
		return err;

	immutable->pkey_tbl_len	= attr.pkey_tbl_len;
	immutable->gid_tbl_len= attr.gid_tbl_len;
	immutable->core_cap_flags = RDMA_CORE_PORT_IBA_IB;
	immutable->max_mad_size = IB_MGMT_MAD_SIZE;

	return 0;
}

static void setup_obj_num_bitmap(struct pib_dev *dev);
static int init_port(struct pib_dev *dev, u8 port_num);


static enum rdma_link_layer
pib_get_link_layer(struct ib_device *device, u32 port_num)
{
	return IB_LINK_LAYER_INFINIBAND;
}


static int pib_query_gid(struct ib_device *ibdev, u32 port_num, int index,
			 union ib_gid *gid)
{
	struct pib_dev *dev;
	unsigned long flags;

	if (!ibdev)
		return -EINVAL;

	dev = to_pdev(ibdev);

	if (port_num < 1 || ibdev->phys_port_cnt < port_num)
		return -EINVAL;

	if (index < 0 || PIB_GID_PER_PORT <= index)
		return -EINVAL;
	
	if (!gid)
		return -ENOMEM;

	spin_lock_irqsave(&dev->lock, flags);
	*gid = dev->ports[port_num - 1].gid[index];
	spin_unlock_irqrestore(&dev->lock, flags);

	return 0;
}


void pib_fill_grh(struct pib_dev *dev, u8 port_num, struct ib_grh *dest, const struct ib_global_route *src)
{
	dest->version_tclass_flow =
		cpu_to_be32((6 << 28)|(src->traffic_class << 20)|(src->flow_label & 0xFFFFF));
	dest->paylen	= cpu_to_be16(0); /* @todo */
	dest->next_hdr  = 0;
	dest->hop_limit = src->hop_limit;
	dest->sgid	= dev->ports[port_num - 1].gid[(src->sgid_index < PIB_GID_PER_PORT) ? src->sgid_index : 0];
	dest->dgid	= src->dgid;
}


static int pib_query_pkey(struct ib_device *ibdev, u32 port_num, u16 index, u16 *pkey)
{
	struct pib_dev *dev;
	unsigned long flags;

	if (!ibdev)
		return -EINVAL;

	dev = to_pdev(ibdev);

	spin_lock_irqsave(&dev->lock, flags);
	if (index < PIB_PKEY_TABLE_LEN)
		*pkey = be16_to_cpu(dev->ports[port_num - 1].pkey_table[index]);
	else
		*pkey = 0;
	spin_unlock_irqrestore(&dev->lock, flags);

	return 0;
}


static int pib_modify_device(struct ib_device *ibdev, int mask,
			     struct ib_device_modify *props)
{
	struct pib_dev *dev;
	unsigned long flags;

	pib_debug("pib: pib_modify_device: mask=%x\n", mask);

	if (!ibdev)
		return -EINVAL;

	dev = to_pdev(ibdev);

	pib_trace_api(dev, PIB_USER_VERBS_CMD_MODIFY_DEVICE, 0);

	if (mask & ~(IB_DEVICE_MODIFY_SYS_IMAGE_GUID|IB_DEVICE_MODIFY_NODE_DESC))
		return -EOPNOTSUPP;

	spin_lock_irqsave(&dev->lock, flags);
	if (mask & IB_DEVICE_MODIFY_NODE_DESC)
		/* @todo ポート毎の処理 (c.f. qib_node_desc_chg) */
		memcpy(dev->ib_dev.node_desc, props->node_desc, sizeof(props->node_desc));

	if (mask & IB_DEVICE_MODIFY_SYS_IMAGE_GUID)
		/* @todo ポート毎の処理 (c.f. qib_sys_guid_chg) */
		dev->ib_dev_attr.sys_image_guid = props->sys_image_guid;
	spin_unlock_irqrestore(&dev->lock, flags);

	return 0;
}


static int pib_modify_port(struct ib_device *ibdev, u32 port_num, int mask,
			      struct ib_port_modify *props)
{
	struct pib_dev *dev;
	unsigned long flags;

	pib_debug("pib: pib_modify_port: port=%u, mask=%x,%x,%x\n",
		  port_num, mask, props->set_port_cap_mask, props->clr_port_cap_mask);

	if (!ibdev)
		return -EINVAL;

	dev = to_pdev(ibdev);

	pib_trace_api(dev, PIB_USER_VERBS_CMD_MODIFY_PORT, port_num);

	if (mask & ~(IB_PORT_SHUTDOWN|IB_PORT_INIT_TYPE|IB_PORT_RESET_QKEY_CNTR))
		return -EOPNOTSUPP;

	spin_lock_irqsave(&dev->lock, flags);
	if (mask & IB_PORT_INIT_TYPE)
		pib_debug("pib: pib_modify_port: init type\n");

	if (mask & IB_PORT_SHUTDOWN)
		pib_debug("pib: pib_modify_port: port shutdown\n");

	if (mask & IB_PORT_RESET_QKEY_CNTR)
		pib_debug("pib: pib_modify_port: port reset qkey control\n");

	dev->ports[port_num - 1].ib_port_attr.port_cap_flags |= props->set_port_cap_mask;
	dev->ports[port_num - 1].ib_port_attr.port_cap_flags &= ~props->clr_port_cap_mask;

	/* @todo port_cap_flags 変化を伝達 */
	spin_unlock_irqrestore(&dev->lock, flags);

	return 0;
}

static const struct ib_device_ops pib_ops = {
	.owner			= THIS_MODULE,
	.driver_id		= RDMA_DRIVER_QIB,
	.uverbs_abi_ver		= PIB_UVERBS_ABI_VERSION,

	.device_group		= &pib_attr_group,
	.get_dev_fw_str		= get_dev_fw_str,
	.query_device		= pib_query_device,
	.query_port		= pib_query_port,
	.get_link_layer		= pib_get_link_layer,
	.query_gid		= pib_query_gid,
	.query_pkey		= pib_query_pkey,
	.modify_device		= pib_modify_device,
	.modify_port		= pib_modify_port,
	.alloc_ucontext		= pib_alloc_ucontext,
	.dealloc_ucontext	= pib_dealloc_ucontext,
	.alloc_pd		= pib_alloc_pd,
	.dealloc_pd		= pib_dealloc_pd,
	.create_ah		= pib_create_ah,
	.create_user_ah		= pib_create_ah,
	.modify_ah		= pib_modify_ah,
	.query_ah		= pib_query_ah,
	.destroy_ah		= pib_destroy_ah,
	.create_srq		= pib_create_srq,
	.modify_srq		= pib_modify_srq,
	.query_srq		= pib_query_srq,
	.destroy_srq		= pib_destroy_srq,
	.post_srq_recv		= pib_post_srq_recv,
	.create_qp		= pib_create_qp,
	.modify_qp		= pib_modify_qp,
	.query_qp		= pib_query_qp,
	.destroy_qp		= pib_destroy_qp,
	.post_send		= pib_post_send,
	.post_recv		= pib_post_recv,
	.create_cq		= pib_create_cq,
	.modify_cq		= pib_modify_cq,
	.destroy_cq		= pib_destroy_cq,
	.poll_cq		= pib_poll_cq,
	.req_notify_cq		= pib_req_notify_cq,
	.get_dma_mr		= pib_get_dma_mr,
	.reg_user_mr		= pib_reg_user_mr,
	.dereg_mr		= pib_dereg_mr,
	.attach_mcast		= pib_attach_mcast,
	.detach_mcast		= pib_detach_mcast,
	.process_mad		= pib_process_mad,
	.get_port_immutable	= pib_get_port_immutable,

	INIT_RDMA_OBJ_SIZE(ib_ah, pib_ah, ib_ah),
	INIT_RDMA_OBJ_SIZE(ib_cq, pib_cq, ib_cq),
	INIT_RDMA_OBJ_SIZE(ib_pd, pib_pd, ib_pd),
	INIT_RDMA_OBJ_SIZE(ib_qp, pib_qp, ib_qp),
	INIT_RDMA_OBJ_SIZE(ib_srq, pib_srq, ib_srq),
	INIT_RDMA_OBJ_SIZE(ib_ucontext, pib_ucontext, ib_ucontext),
};


static int init_card(struct pib_card *card, int dev_id)
{
	card->type	= type[dev_id]     ?: "pib";
	card->firmware	= firmware[dev_id] ?: "0.0.0";
	card->revision	= revision[dev_id] ?: "0";
	card->board	= board[dev_id]    ?: "pib";
	card->rate	= rate[dev_id]     ?: 400;

	if (!find_speed(card->rate)) {
		pr_err("pib: rate %u is none of 10, 20, 40, 56, 100, 200 and 400\n", card->rate);
		return -EINVAL;
	}

	if (!guid[dev_id]) {
		card->guid = pib_hca_guid_base | ((3 + dev_id) << 8);
	} else if (kstrtou64(guid[dev_id], 16, &card->guid) || !card->guid) {
		pr_err("pib: guid %s is not a number of 16 hex digits\n", guid[dev_id]);
		return -EINVAL;
	}

	return 0;
}


/* Three numbers in the way that is common: 32 bits, 16 and 16 */
static u64 firmware_number(const char *s)
{
	unsigned int a = 0, b = 0, c = 0;

	if (sscanf(s, "%u.%u.%u", &a, &b, &c) != 3)
		return 0;

	return ((u64)a << 32) | ((b & 0xFFFF) << 16) | (c & 0xFFFF);
}


static struct pib_dev *pib_dev_add(int dev_id)
{
	int i;
	struct pib_dev *dev;
	struct pib_card card;
	struct ib_device_attr ib_dev_attr = {
		.max_mr_size         = 0xffffffffffffffffULL,
		.page_size_cap       = 0xfffffe00UL, /* @todo */
		.vendor_id           = 1U,
		.vendor_part_id      = 1U,
		.hw_ver              = 0U,
		.max_qp              = PIB_MAX_QP,
		.max_qp_wr           = 16351,
		.device_cap_flags    = PIB_DEVICE_CAP_FLAGS,

		.max_send_sge        = PIB_MAX_SGE,
		.max_recv_sge        = PIB_MAX_SGE,
		.max_sge_rd          =       0,
		.max_cq              = PIB_MAX_CQ - 1, /* CQ0 is invalid */
		.max_cqe             = 4194303,
		.max_mr              = PIB_MAX_MR - 1, /* MR0 is invalid */
		.max_pd              = PIB_MAX_PD - 1, /* PD0 is invalid */
		.max_qp_rd_atom      = PIB_MAX_RD_ATOM,
		.max_res_rd_atom     = 2096128,
		.max_qp_init_rd_atom =     128,
		.atomic_cap          = IB_ATOMIC_GLOB,
		.masked_atomic_cap   = IB_ATOMIC_GLOB,
		.max_mw              =       0,
		.max_mcast_grp       =    8192,
		.max_mcast_qp_attach = PIB_MCAST_QP_ATTACH,
		.max_total_mcast_qp_attach = 2031616,
		.max_ah              = PIB_MAX_AH - 1, /* AH0 is invalid */
		.max_srq             = PIB_MAX_SRQ - 1, /* SRQ0 is invalid */
		.max_srq_wr          =   16383,
		.max_srq_sge         = PIB_MAX_SGE -1, /* For Mellanox HCA simulation, max_srq_sge is set to max_sge - 1. */
		.max_fast_reg_page_list_len = 0,
		.max_pkeys           = PIB_PKEY_TABLE_LEN,
		.local_ca_ack_delay  = pib_get_local_ca_ack_delay(),
	};

	if (init_card(&card, dev_id))
		return NULL;

	ib_dev_attr.fw_ver = firmware_number(card.firmware);
	ib_dev_attr.sys_image_guid = cpu_to_be64(card.guid);

	dev = ib_alloc_device(pib_dev, ib_dev);
	if (!dev) {
		pr_err("pib: Device struct alloc failed\n");
		return NULL;
	}

	dev->dev_id			= dev_id;
	dev->card			= card;

	dev->ib_dev.node_type		= RDMA_NODE_IB_CA;
	dev->ib_dev.node_guid		= cpu_to_be64(card.guid);
	dev->ib_dev.local_dma_lkey	= PIB_LOCAL_DMA_LKEY;
	dev->ib_dev.phys_port_cnt	= pib_phys_port_cnt;
	dev->ib_dev.num_comp_vectors	= num_possible_cpus();

	snprintf(dev->ib_dev.node_desc, sizeof(dev->ib_dev.node_desc), "%s pib HCA-%d", init_uts_ns.name.nodename, dev_id + 1);

	dev->ib_dev.uverbs_cmd_mask	|=
		(1ULL << IB_USER_VERBS_CMD_POLL_CQ)             |
		(1ULL << IB_USER_VERBS_CMD_REQ_NOTIFY_CQ)       |
		(1ULL << IB_USER_VERBS_CMD_POST_SEND)		|
		(1ULL << IB_USER_VERBS_CMD_POST_RECV)		|
		(1ULL << IB_USER_VERBS_CMD_POST_SRQ_RECV);

	ib_set_device_ops(&dev->ib_dev, &pib_ops);
	dev->ib_dev.dev.parent		= pib_parent;

	spin_lock_init(&dev->lock);
	init_completion(&dev->thread.completion);

	INIT_LIST_HEAD(&dev->ucontext_head);
	INIT_LIST_HEAD(&dev->pd_head);
	INIT_LIST_HEAD(&dev->mr_head);
	INIT_LIST_HEAD(&dev->srq_head);
	INIT_LIST_HEAD(&dev->ah_head);
	INIT_LIST_HEAD(&dev->cq_head);
	INIT_LIST_HEAD(&dev->qp_head);

	dev->last_qp_num		= pib_random() & PIB_QPN_MASK;
	dev->qp_table			= RB_ROOT;

	spin_lock_init(&dev->qp_sched.lock);
	dev->qp_sched.wakeup_time	= jiffies;
	dev->qp_sched.rb_root		= RB_ROOT;

	spin_lock_init(&dev->wq_sched.lock);
	INIT_LIST_HEAD(&dev->wq_sched.head);
	INIT_LIST_HEAD(&dev->wq_sched.timer_head);

	dev->ib_dev_attr		= ib_dev_attr;

	dev->mcast_table		= vzalloc(sizeof(struct list_head) * (PIB_MAX_LID - PIB_MCAST_LID_BASE));
	if (!dev->mcast_table)
		goto err_mcast_table;

	for (i=0 ; i<PIB_MAX_LID - PIB_MCAST_LID_BASE ; i++)
		INIT_LIST_HEAD(&dev->mcast_table[i]);

	dev->ports	= vzalloc(sizeof(struct pib_port) * dev->ib_dev.phys_port_cnt);
	if (!dev->ports)
		goto err_ports;

	dev->obj_num_bitmap	= vzalloc(PIB_MAX_OBJS / BITS_PER_BYTE);
	if (!dev->obj_num_bitmap)
		goto err_obj_num_bitmap;

	setup_obj_num_bitmap(dev);

	for (i=0 ; i < dev->ib_dev.phys_port_cnt ; i++)
		if (init_port(dev, i + 1))
			goto err_init_port;

	if (pib_create_kthread(dev))
		goto err_create_kthread;

	/* A null device: addresses for "DMA" are the kernel's own */
	if (ib_register_device(&dev->ib_dev, name[dev_id] ?: "pib_%d", NULL))
		goto err_register_ibdev;

	pib_start_kthread(dev);

	pr_info("pib: add HCA (dev_id=%d, ports=%u)\n",
		dev->dev_id, dev->ib_dev.phys_port_cnt);

	return dev;

err_register_ibdev:
	pib_release_kthread(dev);

err_create_kthread:
err_init_port:

	vfree(dev->obj_num_bitmap);
err_obj_num_bitmap:

	vfree(dev->ports);
err_ports:

	vfree(dev->mcast_table);
err_mcast_table:

	ib_dealloc_device(&dev->ib_dev);

	return NULL;
}


static void setup_obj_num_bitmap(struct pib_dev *dev)
{
	unsigned long *bitmap = dev->obj_num_bitmap;

	bitmap_set(bitmap, PIB_BITMAP_CONTEXT_START, 1);
	bitmap_set(bitmap, PIB_BITMAP_PD_START,      1);
	bitmap_set(bitmap, PIB_BITMAP_SRQ_START,     1);
	bitmap_set(bitmap, PIB_BITMAP_CQ_START,      1);
	bitmap_set(bitmap, PIB_BITMAP_MR_START,      1);
	bitmap_set(bitmap, PIB_BITMAP_AH_START,      1);

	bitmap_set(bitmap, PIB_BITMAP_QP_START + PIB_QP0,          1);
	bitmap_set(bitmap, PIB_BITMAP_QP_START + PIB_QP1,          1);
	bitmap_set(bitmap, PIB_BITMAP_QP_START + PIB_LINK_QP,      1);
	bitmap_set(bitmap, PIB_BITMAP_QP_START + IB_MULTICAST_QPN, 1);

}


static int init_port(struct pib_dev *dev, u8 port_num)
{
	const struct pib_speed *speed = find_speed(dev->card.rate);
	struct pib_port *port;
	struct ib_port_attr ib_port_attr = {
		.state           = IB_PORT_INIT,
		.max_mtu         = IB_MTU_4096,
		.active_mtu      = IB_MTU_256,
		.gid_tbl_len     = PIB_GID_PER_PORT,
		.port_cap_flags  = PIB_PORT_CAP_FLAGS,
		.max_msg_sz      = PIB_MAX_PAYLOAD_LEN,
		.bad_pkey_cntr   = 0U,
		.qkey_viol_cntr  = 0U,
		.pkey_tbl_len    = PIB_PKEY_TABLE_LEN,
		.lid             = 0U,
		.sm_lid          = 0U,
		.lmc             = 0U,
		.max_vl_num      = 4U,
		.sm_sl           = 0U,
		.subnet_timeout  = 0U,
		.init_type_reply = 0U,
		.active_width    = IB_WIDTH_4X,
		.active_speed    = speed->active,
		.phys_state      = PIB_PHYS_PORT_LINK_UP,
	};

	port = &dev->ports[port_num - 1];

	port->port_num	   = port_num;
	port->ib_port_attr = ib_port_attr;

	/*
	 * @see IBA Spec. Vol.1 4.1.1
	 */
	port->gid[0].global.subnet_prefix =
		/* default GID prefix */
		cpu_to_be64(0xFE80000000000000ULL);
	port->gid[0].global.interface_id  =
		cpu_to_be64(dev->card.guid + port_num);

	port->link_width_enabled = PIB_LINK_WIDTH_SUPPORTED;
	port->link_speed_supported = port->link_speed_enabled = speed->supported;
	port->link_speed_ext_supported = port->link_speed_ext_enabled = speed->ext_supported;

	/* The rest is the subnet manager's to fill */
	port->pkey_table[0] = IB_DEFAULT_PKEY_FULL;

	port->is_connected = false;
	port->ib_port_attr.phys_state = PIB_PHYS_PORT_POLLING;
	port->ib_port_attr.state      = IB_PORT_DOWN;

	PIB_INIT_WORK(&port->link.work, dev, port, pib_netd_comm_handler);

	return 0;
}


u32 pib_alloc_obj_num(struct pib_dev *dev, u32 start, u32 size, u32 *last_num_p)
{
	u32 n;
	unsigned long *bitmap = dev->obj_num_bitmap + start / BITS_PER_LONG;
	
	lockdep_assert_held(&dev->lock);

	n = *last_num_p + 1;

	n = find_next_zero_bit(bitmap, size, n);
	if (n != size)
		goto found;

	n = find_next_zero_bit(bitmap, size, 1);
	if (n != size)
		goto found;

	return (u32)-1;

found:
	bitmap_set(bitmap, n, 1);

	*last_num_p = n;

	return n;
}


void pib_dealloc_obj_num(struct pib_dev *dev, u32 start, u32 index)
{
	unsigned long *bitmap = dev->obj_num_bitmap + start / BITS_PER_LONG;

	lockdep_assert_held(&dev->lock);

	bitmap_clear(bitmap, index, 1);
}


static void pib_dev_remove(struct pib_dev *dev)
{
	pr_info("pib: remove HCA (dev_id=%d)\n", dev->dev_id);

	ib_unregister_device(&dev->ib_dev);

	pib_release_kthread(dev);

	/* The thread may have raised an event after the core had waited for all */
	flush_workqueue(ib_wq);

	pib_stop_delayed_queue(dev);

	vfree(dev->ports);
	vfree(dev->obj_num_bitmap);
	vfree(dev->mcast_table);

	ib_dealloc_device(&dev->ib_dev);
}


static int pib_kmem_cache_create(void)
{
	pib_mr_cachep = kmem_cache_create("pib_mr",
					  sizeof(struct pib_mr), 0,
					  SLAB_ACCOUNT, NULL);

	if (!pib_mr_cachep)
		return -1;
	
	pib_send_wqe_cachep = kmem_cache_create("pib_send_wqe",
						sizeof(struct pib_send_wqe), 0,
						SLAB_ACCOUNT, NULL);

	if (!pib_send_wqe_cachep)
		return -1;

	pib_recv_wqe_cachep = kmem_cache_create("pib_recv_wqe",
						sizeof(struct pib_recv_wqe) ,0,
						SLAB_ACCOUNT, NULL);

	if (!pib_recv_wqe_cachep)
		return -1;

	pib_ack_cachep = kmem_cache_create("pib_ack",
					   sizeof(struct pib_ack) ,0,
					   SLAB_ACCOUNT, NULL);
	
	if (!pib_ack_cachep)
		return -1;

	pib_cqe_cachep = kmem_cache_create("pib_cqe",
					   sizeof(struct pib_cqe), 0,
					   SLAB_ACCOUNT, NULL);

	if (!pib_cqe_cachep)
		return -1;

	pib_mcast_link_cachep = kmem_cache_create("pib_mcast_link",
					   sizeof(struct pib_mcast_link), 0,
					   SLAB_ACCOUNT, NULL);

	if (!pib_mcast_link_cachep)
		return -1;

	return 0;
}


static void pib_kmem_cache_destroy(void)
{
	if (pib_mr_cachep)
		kmem_cache_destroy(pib_mr_cachep);

	if (pib_send_wqe_cachep)
		kmem_cache_destroy(pib_send_wqe_cachep);

	if (pib_recv_wqe_cachep)
		kmem_cache_destroy(pib_recv_wqe_cachep);

	if (pib_ack_cachep)
		kmem_cache_destroy(pib_ack_cachep);

	if (pib_cqe_cachep)
		kmem_cache_destroy(pib_cqe_cachep);

	if (pib_mcast_link_cachep)
		kmem_cache_destroy(pib_mcast_link_cachep);

	pib_mr_cachep = NULL;
	pib_send_wqe_cachep = NULL;
	pib_recv_wqe_cachep = NULL;
	pib_ack_cachep = NULL;
	pib_cqe_cachep = NULL;
	pib_mcast_link_cachep = NULL;
}


/*
 *  pib's 64-bits GUID is derived from the 48-bits MAC address of the first
 *  effective Ethernet NIC on this host.
 */
static void get_hca_guid_base(void)
{
	int i;
	struct net_device *dev;

	rtnl_lock();
	for_each_netdev(&init_net, dev) {
		if (dev->flags & IFF_LOOPBACK)
			continue;

		if (!dev->dev_addr)
			continue;

		for (i=0 ; i<ETH_ALEN ; i++) {
			pib_hca_guid_base |= (u8)dev->dev_addr[i];
			pib_hca_guid_base <<= 8;
		}
		
		pib_hca_guid_base <<= (sizeof(pib_hca_guid_base) - ETH_ALEN - 1) * 8;
		break;
	}
	rtnl_unlock();

	if (pib_hca_guid_base == 0)
		pib_hca_guid_base = 0xCafeBabe0000ULL;
}


static int parse_multi_host_mode(void)
{
	struct sockaddr_in *in4;

	if (!server_addr) {
		pr_err("pib: addr, the address of pibnetd, has to be given\n");
		return -EINVAL;
	}

	if (server_port == 0) {
		pr_err("pib: the specified value of port is out of range\n");
		return -EINVAL;
	}

	in4 = kzalloc(sizeof(*in4), GFP_KERNEL);
	if (!in4)
		return -ENOMEM;

	/* The sockets of the cards are of IPv4 */
	if (!in4_pton(server_addr, -1, (u8 *)&in4->sin_addr.s_addr, -1, NULL)) {
		pr_err("pib: addr %s is not an IPv4 address\n", server_addr);
		kfree(in4);
		return -EINVAL;
	}

	in4->sin_family = AF_INET;
	in4->sin_port   = htons(server_port);

	pib_netd_sockaddr = (struct sockaddr *)in4;
	pib_netd_socklen  = sizeof(*in4);
	pr_info("pib: pibnetd's IP address: %s\n", server_addr);

	return 0;
}


static int __init pib_init(void)
{
	int i, j, err = 0;

	pr_info("pib: " PIB_DRIVER_DESCRIPTION " v" PIB_DRIVER_VERSION "\n");

	if (pib_num_hca == 0)
		pib_num_hca = max3(nr_name, nr_guid, 1U);

	if (PIB_MAX_HCA < pib_num_hca) {
		pr_err("pib: num_hca(%u) out of range [1, %u]\n", pib_num_hca, PIB_MAX_HCA);
		return -EINVAL;
	}

	if ((pib_phys_port_cnt < 1) || (PIB_MAX_PORTS < pib_phys_port_cnt)) {
		pr_err("pib: phys_port_cnt(%u) out of range [1, %u]\n", pib_phys_port_cnt, PIB_MAX_PORTS);
		return -EINVAL;
	}

	err = parse_multi_host_mode();
	if (err < 0)
		return err;

	get_hca_guid_base();

	pib_parent = root_device_register("pib");
	if (IS_ERR(pib_parent)) {
		kfree(pib_netd_sockaddr);
		return PTR_ERR(pib_parent);
	}

	if (pib_kmem_cache_create()) {
		err = -ENOMEM;
		goto err_kmem_cache_destroy;
	}
	
	for (i=0 ; i<pib_num_hca ; i++) {
		pib_devs[i] = pib_dev_add(i);
		if (!pib_devs[i]) {
			err = -ENODEV;
			goto err_ib_add;
		}
	}

	return 0;

err_ib_add:
	for (j=i - 1 ; 0 <= j ; j--)
		if (pib_devs[j]) {
			pib_dev_remove(pib_devs[j]);
			pib_devs[j] = NULL;
		}

err_kmem_cache_destroy:
	pib_kmem_cache_destroy();
	root_device_unregister(pib_parent);
	kfree(pib_netd_sockaddr);
	pib_netd_sockaddr = NULL;

	return err;
}


static void __exit pib_cleanup(void)
{
	int i;

	pr_info("pib: unload\n");

	for (i = pib_num_hca - 1 ; 0 <= i ; i--)
		if (pib_devs[i]) {
			pib_dev_remove(pib_devs[i]);
			pib_devs[i] = NULL;
		}

	root_device_unregister(pib_parent);
	kfree(pib_netd_sockaddr);

	pib_kmem_cache_destroy();
}


module_init(pib_init);
module_exit(pib_cleanup);
