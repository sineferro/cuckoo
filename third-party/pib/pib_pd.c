/*
 * pib_pd.c - Protection Domain(PD) functions
 *
 * Copyright (c) 2013,2014 Minoru NAKAMURA <nminoru@nminoru.jp>
 * Changed for cuckoo, 2026: README.md says what.
 *
 * This code is licenced under the GPL version 2 or BSD license.
 */
#include <linux/module.h>
#include <linux/init.h>
#include <linux/vmalloc.h>

#include "pib.h"
#include "pib_spinlock.h"
#include "pib_trace.h"


int pib_alloc_pd(struct ib_pd *ibpd, struct ib_udata *udata)
{
	struct pib_dev *dev = to_pdev(ibpd->device);
	struct pib_pd *pd = to_ppd(ibpd);
	unsigned long flags;
	u32 pd_num;

	INIT_LIST_HEAD(&pd->list);
	pd->creation_time = ktime_get_real();

	spin_lock_init(&pd->lock);

	spin_lock_irqsave(&dev->lock, flags);
	pd_num = pib_alloc_obj_num(dev, PIB_BITMAP_PD_START, PIB_MAX_PD, &dev->last_pd_num);
	if (pd_num == (u32)-1) {
		spin_unlock_irqrestore(&dev->lock, flags);
		return -ENOMEM;
	}
	dev->nr_pd++;
	list_add_tail(&pd->list, &dev->pd_head);
	pd->pd_num = pd_num;
	spin_unlock_irqrestore(&dev->lock, flags);

	pd->mr_table = __vmalloc(sizeof(struct pib_mr*) * PIB_MAX_MR_PER_PD, GFP_KERNEL_ACCOUNT | __GFP_ZERO);
	if (!pd->mr_table)
		goto err_mr_table;

	pib_trace_api(dev, IB_USER_VERBS_CMD_ALLOC_PD, pd_num);

	return 0;

err_mr_table:
	spin_lock_irqsave(&dev->lock, flags);
	list_del(&pd->list);
	dev->nr_pd--;
	pib_dealloc_obj_num(dev, PIB_BITMAP_PD_START, pd_num);
	spin_unlock_irqrestore(&dev->lock, flags);

	return -ENOMEM;
}


int pib_dealloc_pd(struct ib_pd *ibpd, struct ib_udata *udata)
{
	struct pib_dev *dev;
	struct pib_pd *pd;
	unsigned long flags;

	if (!ibpd)
		return 0;

	dev = to_pdev(ibpd->device);
	pd  = to_ppd(ibpd);

	pib_trace_api(dev, IB_USER_VERBS_CMD_DEALLOC_PD, pd->pd_num);

	spin_lock_irqsave(&pd->lock, flags);
	if (pd->nr_mr > 0)
		pr_err("pib: pib_dealloc_pd: nr_mr=%d\n", pd->nr_mr);
	spin_unlock_irqrestore(&pd->lock, flags);

	vfree(pd->mr_table);

	spin_lock_irqsave(&dev->lock, flags);
	list_del(&pd->list);
	dev->nr_pd--;
	pib_dealloc_obj_num(dev, PIB_BITMAP_PD_START, pd->pd_num);
	spin_unlock_irqrestore(&dev->lock, flags);

	return 0;
}
