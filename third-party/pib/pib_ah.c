/*
 * pib_ah.c - Address Handle(AH) functions
 *
 * Copyright (c) 2013,2014 Minoru NAKAMURA <nminoru@nminoru.jp>
 * Changed for cuckoo, 2026: README.md says what.
 *
 * This code is licenced under the GPL version 2 or BSD license.
 */
#include <linux/module.h>
#include <linux/init.h>

#include "pib.h"
#include "pib_trace.h"


int pib_create_ah(struct ib_ah *ibah, struct rdma_ah_init_attr *init_attr, struct ib_udata *udata)
{
	struct pib_dev *dev = to_pdev(ibah->device);
	struct pib_ah *ah = to_pah(ibah);
	unsigned long flags;
	u32 ah_num;

	INIT_LIST_HEAD(&ah->list);
	ah->creation_time = ktime_get_real();

	spin_lock_irqsave(&dev->lock, flags);
	ah_num = pib_alloc_obj_num(dev, PIB_BITMAP_AH_START, PIB_MAX_AH, &dev->last_ah_num);
	if (ah_num == (u32)-1) {
		spin_unlock_irqrestore(&dev->lock, flags);
		return -ENOMEM;
	}
	dev->nr_ah++;
	list_add_tail(&ah->list, &dev->ah_head);
	ah->ah_num = ah_num;
	spin_unlock_irqrestore(&dev->lock, flags);

	ah->ib_ah_attr = *init_attr->ah_attr;
	ah->ib_ah_attr.grh.sgid_attr = NULL; /* the core has its own */

	pib_trace_api(dev, IB_USER_VERBS_CMD_CREATE_AH, ah_num);

	return 0;
}


int pib_modify_ah(struct ib_ah *ibah, struct rdma_ah_attr *ah_attr)
{
	struct pib_dev *dev;
	struct pib_ah *ah;

	if (!ibah || !ah_attr)
		return -EINVAL;

	dev = to_pdev(ibah->device);
	ah = to_pah(ibah);

	pib_trace_api(dev, IB_USER_VERBS_CMD_MODIFY_AH, ah->ah_num);

	ah->ib_ah_attr = *ah_attr;
	ah->ib_ah_attr.grh.sgid_attr = NULL;

	return 0;
}


int pib_query_ah(struct ib_ah *ibah, struct rdma_ah_attr *ah_attr)
{
	struct pib_dev *dev;
	struct pib_ah *ah;

	if (!ibah || !ah_attr)
		return -EINVAL;

	dev = to_pdev(ibah->device);
	ah = to_pah(ibah);

	pib_trace_api(dev, IB_USER_VERBS_CMD_QUERY_AH, ah->ah_num);

	*ah_attr = ah->ib_ah_attr;

	return 0;
}


int pib_destroy_ah(struct ib_ah *ibah, u32 ah_flags)
{
	struct pib_dev *dev;
	struct pib_ah *ah;
	unsigned long flags;

	if (!ibah)
		return 0;

	dev = to_pdev(ibah->device);
	ah  = to_pah(ibah);

	pib_trace_api(dev, IB_USER_VERBS_CMD_DESTROY_AH, ah->ah_num);

	spin_lock_irqsave(&dev->lock, flags);
	list_del(&ah->list);
	dev->nr_ah--;
	pib_dealloc_obj_num(dev, PIB_BITMAP_AH_START, ah->ah_num);
	spin_unlock_irqrestore(&dev->lock, flags);

	return 0;
}

