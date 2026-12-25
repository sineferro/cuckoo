/*
 * pib_ucontext.c - User Context functions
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


int pib_alloc_ucontext(struct ib_ucontext *ibucontext, struct ib_udata *udata)
{
	unsigned long flags;
	struct pib_dev *dev = to_pdev(ibucontext->device);
	struct pib_ucontext *ucontext = to_pucontext(ibucontext);
	u32 ucontext_num;

	pib_trace_api(dev, IB_USER_VERBS_CMD_GET_CONTEXT, 0);

	INIT_LIST_HEAD(&ucontext->list);
	ucontext->creation_time = ktime_get_real();

	spin_lock_irqsave(&dev->lock, flags);
	ucontext_num = pib_alloc_obj_num(dev, PIB_BITMAP_CONTEXT_START, PIB_MAX_CONTEXT, &dev->last_ucontext_num);
	if (ucontext_num == (u32)-1) {
		spin_unlock_irqrestore(&dev->lock, flags);
		return -ENOMEM;
	}
	dev->nr_ucontext++;
	list_add_tail(&ucontext->list, &dev->ucontext_head);
	ucontext->ucontext_num = ucontext_num;
	spin_unlock_irqrestore(&dev->lock, flags);

	memcpy(ucontext->comm, current->comm, sizeof(current->comm));
	ucontext->tgid	= current->tgid;

	return 0;
}


void pib_dealloc_ucontext(struct ib_ucontext *ibcontext)
{
	unsigned long flags;
	struct pib_dev *dev;
	struct pib_ucontext *ucontext;

	dev      = to_pdev(ibcontext->device);
	ucontext = to_pucontext(ibcontext);

	pib_trace_api(dev, PIB_USER_VERBS_CMD_DEALLOC_CONTEXT, 0);

	spin_lock_irqsave(&dev->lock, flags);
	list_del(&ucontext->list);
	dev->nr_ucontext--;
	pib_dealloc_obj_num(dev, PIB_BITMAP_CONTEXT_START, ucontext->ucontext_num);
	spin_unlock_irqrestore(&dev->lock, flags);

}
