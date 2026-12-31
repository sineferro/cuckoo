/*
 * pib_mr.c - Memory Region(MR) functions
 *
 * Copyright (c) 2013-2015 Minoru NAKAMURA <nminoru@nminoru.jp>
 * Changed for cuckoo, 2026: README.md says what.
 *
 * This code is licenced under the GPL version 2 or BSD license.
 */
#include <linux/module.h>
#include <linux/init.h>
#include <asm/atomic.h>


#include "pib.h"
#include "pib_spinlock.h"
#include "pib_trace.h"


static struct pib_mr *create_mr(struct pib_dev *dev, struct pib_pd *pd);
static enum ib_wc_status copy_data_with_rkey(struct pib_pd *pd, u32 rkey, void *buffer, u64 address, u64 size, int access_flags, enum pib_mr_direction direction, bool check_only);
static int mr_copy_data(struct pib_mr *mr, void *buffer, u64 offset, u64 size, u64 swap, u64 compare, enum pib_mr_direction direction);
static bool mr_copy_data_sub(void *buffer, void *target_vaddr, u64 range, u64 swap, u64 compare, enum pib_mr_direction direction);


static int
reg_mr(struct pib_pd *pd, struct pib_mr *mr)
{
	int i;
	unsigned long flags;

	/* find an empty slot in mr_table[] */
	spin_lock_irqsave(&pd->lock, flags);
	for (i=0 ; i<PIB_MAX_MR_PER_PD ; i++)
		if (pd->mr_table[i] == NULL)
			goto generate_new_key;
	spin_unlock_irqrestore(&pd->lock, flags);

	return -1;

generate_new_key:
	mr->ib_mr.lkey = (pib_random() & ~PIB_MR_INDEX_MASK) | (i << PIB_MR_INDEX_SHIFT);
	mr->ib_mr.rkey = (pib_random() & ~PIB_MR_INDEX_MASK) | (i << PIB_MR_INDEX_SHIFT);

	if (mr->ib_mr.lkey == PIB_LOCAL_DMA_LKEY)
		goto generate_new_key;

#ifdef PIB_HACK_IMM_DATA_LKEY 
	if (mr->ib_mr.lkey == PIB_IMM_DATA_LKEY)
		goto generate_new_key;
#endif

	pd->mr_table[i] = mr;

	pd->nr_mr++;

	spin_unlock_irqrestore(&pd->lock, flags);

	return 0;
}


struct ib_mr *
pib_get_dma_mr(struct ib_pd *ibpd, int access_flags)
{
	struct pib_dev *dev;
	struct pib_pd *pd;
	struct pib_mr *mr;

	if (!ibpd)
		return ERR_PTR(-EINVAL);

	dev = to_pdev(ibpd->device);
	pd = to_ppd(ibpd);

	mr = create_mr(dev, pd);
	if (IS_ERR(mr))
		return (struct ib_mr *)mr;

	mr->start	= 0;
	mr->length	= (u64)-1;
	mr->virt_addr	= 0;
	mr->access_flags = access_flags;
	mr->is_dma	= 1;

	smp_store_release(&mr->state, PIB_MR_VALID);

	pib_trace_api(dev, IB_USER_VERBS_CMD_REG_MR, mr->mr_num);

	return &mr->ib_mr;
}


struct ib_mr *
pib_reg_user_mr(struct ib_pd *ibpd, u64 start, u64 length,
		u64 virt_addr, int access_flags,
		PIB_DMAH_ARG
		struct ib_udata *udata)
{
	struct pib_dev *dev;
	struct pib_pd *pd;
	struct ib_umem *umem;
	struct pib_mr *mr;

	if (!ibpd)
		return ERR_PTR(-EINVAL);

	pd = to_ppd(ibpd);
	dev = to_pdev(ibpd->device);

	umem = PIB_UMEM_GET(ibpd->device, start, length, access_flags);
	if (IS_ERR(umem))
		return (struct ib_mr *)umem;
	
	mr = create_mr(dev, pd);
	if (IS_ERR(mr))
		goto err_alloc_mr;

	mr->start	= virt_addr; /* keys are used with the address that the program gave them */
	mr->length	= length;
	mr->virt_addr	= virt_addr;
	mr->access_flags = access_flags;
	mr->ib_umem	= umem;

	smp_store_release(&mr->state, PIB_MR_VALID);

	pib_trace_api(dev, IB_USER_VERBS_CMD_REG_MR, mr->mr_num);

	return &mr->ib_mr;

err_alloc_mr:
	ib_umem_release(umem);

	return ERR_PTR(-ENOMEM);
}


/* Its key is known to the card before the caller has said what it is of, so it is not valid yet */
static struct pib_mr *
create_mr(struct pib_dev *dev, struct pib_pd *pd)
{
	struct pib_mr *mr;
	unsigned long flags;
	u32 mr_num;

	mr = kmem_cache_zalloc(pib_mr_cachep, GFP_KERNEL);
	if (!mr)
		return ERR_PTR(-ENOMEM);

	INIT_LIST_HEAD(&mr->list);
	mr->creation_time = ktime_get_real();

	spin_lock_irqsave(&dev->lock, flags);
	mr_num = pib_alloc_obj_num(dev, PIB_BITMAP_MR_START, PIB_MAX_MR, &dev->last_mr_num);
	if (mr_num == (u32)-1) {
		spin_unlock_irqrestore(&dev->lock, flags);
		goto err_alloc_mr_num;
	}
	dev->nr_mr++;
	list_add_tail(&mr->list, &dev->mr_head);
	mr->mr_num = mr_num;
	spin_unlock_irqrestore(&dev->lock, flags);

	if (reg_mr(pd, mr))
		goto err_reg_mr;

	return mr;

err_reg_mr:
	spin_lock_irqsave(&dev->lock, flags);
	list_del(&mr->list);
	dev->nr_mr--;
	pib_dealloc_obj_num(dev, PIB_BITMAP_MR_START, mr_num);
	spin_unlock_irqrestore(&dev->lock, flags);

err_alloc_mr_num:
	kmem_cache_free(pib_mr_cachep, mr);

	return ERR_PTR(-ENOMEM);
}


int
pib_dereg_mr(struct ib_mr *ibmr, struct ib_udata *udata)
{
	int ret = 0;
	struct pib_dev *dev;
	struct pib_mr *mr, *mr_comp;
	struct pib_pd *pd;
	unsigned long flags;
	u32 lkey;

	if (!ibmr)
		return -EINVAL;

	dev = to_pdev(ibmr->device);
	mr  = to_pmr(ibmr);
	pd  = to_ppd(ibmr->pd);

	pib_trace_api(dev, IB_USER_VERBS_CMD_DEREG_MR, mr->mr_num);

	spin_lock_irqsave(&pd->lock, flags);
	lkey = (mr->ib_mr.lkey & PIB_MR_INDEX_MASK) >> PIB_MR_INDEX_SHIFT;
	mr_comp = pd->mr_table[lkey];
	if (mr == mr_comp) {
		pd->mr_table[lkey] = NULL;
		pd->nr_mr--;
	} else {
		pr_err("pib: MR(%u) don't be registered in PD(%u) (pib_dereg_mr)\n",
		       mr->mr_num, pd->pd_num);
		ret = -ENOENT;
	}
	spin_unlock_irqrestore(&pd->lock, flags);

	if (mr->ib_umem)
		ib_umem_release(mr->ib_umem);

	spin_lock_irqsave(&dev->lock, flags);
	list_del(&mr->list);
	dev->nr_mr--;
	pib_dealloc_obj_num(dev, PIB_BITMAP_MR_START, mr->mr_num);
	spin_unlock_irqrestore(&dev->lock, flags);

	kmem_cache_free(pib_mr_cachep, mr);

	return ret;
}



/* The end is not computed, as it may be past that of the numbers */
static bool is_in_mr(const struct pib_mr *mr, u64 address, u64 size)
{
	return (mr->start <= address) && (address - mr->start <= mr->length) && (size <= mr->length - (address - mr->start));
}


enum ib_wc_status
pib_util_mr_copy_data(struct pib_pd *pd, struct ib_sge *sge_array, int num_sge, void *buffer, u64 offset, u64 size, int access_flags, enum pib_mr_direction direction)
{
	int i;

	if (PIB_MAX_PAYLOAD_LEN < size)
		return IB_WC_LOC_LEN_ERR;

	if (size == 0)
		return IB_WC_SUCCESS;

	for (i=0 ; i<num_sge ; i++) {
		struct ib_sge sge = sge_array[i];
		struct pib_mr *mr;
		u64 range, mr_base;

		/* This one is before what is asked for, or it is empty and its key is not looked at */
		if (sge.length <= offset) {
			offset -= sge.length;
			continue;
		}

		mr = pd->mr_table[(sge.lkey & PIB_MR_INDEX_MASK) >> PIB_MR_INDEX_SHIFT];

		if (!mr)
			return IB_WC_LOC_PROT_ERR;

		if (mr->state != PIB_MR_VALID)
			return IB_WC_LOC_PROT_ERR; /* @todo */

		if (sge.lkey != mr->ib_mr.lkey)
			return IB_WC_LOC_PROT_ERR;

		if ((mr->access_flags & access_flags) != access_flags)
			return IB_WC_LOC_PROT_ERR;

		range = min_t(u64, sge.length - offset, size);

		if (!is_in_mr(mr, sge.addr + offset, range))
			return IB_WC_LOC_PROT_ERR;

		mr_base = sge.addr + offset - mr->start;

		if (mr_copy_data(mr, buffer, mr_base, range, 0, 0, direction))
			return IB_WC_LOC_PROT_ERR;

		buffer += range;
		size   -= range;
		offset  = 0;

		if (size == 0)
			return IB_WC_SUCCESS;
	}

	/* There is less room than data */
	return IB_WC_LOC_LEN_ERR;
}


enum ib_wc_status
pib_util_mr_verify_rkey_validation(struct pib_pd *pd, u32 rkey, u64 address, u64 size, int access_flags)
{
	return copy_data_with_rkey(pd, rkey, NULL, address, size, access_flags, PIB_MR_CHECK, true);
}


enum ib_wc_status
pib_util_mr_copy_data_with_rkey(struct pib_pd *pd, u32 rkey, void *buffer, u64 address, u64 size, int access_flags, enum pib_mr_direction direction)
{
	return copy_data_with_rkey(pd, rkey, buffer, address, size, access_flags, direction, false);
}


static enum ib_wc_status
copy_data_with_rkey(struct pib_pd *pd, u32 rkey, void *buffer, u64 address, u64 size, int access_flags, enum pib_mr_direction direction, bool check_only)
{
	struct pib_mr *mr;

	if (PIB_MAX_PAYLOAD_LEN < size)
		return IB_WC_LOC_LEN_ERR;

	if (size == 0)
		return IB_WC_SUCCESS;

	mr = pd->mr_table[(rkey & PIB_MR_INDEX_MASK) >> PIB_MR_INDEX_SHIFT];

	if (!mr)
		return IB_WC_LOC_PROT_ERR;

	if (mr->state != PIB_MR_VALID)
		return IB_WC_LOC_PROT_ERR; /* @todo */

	if (rkey != mr->ib_mr.rkey)
		return IB_WC_LOC_PROT_ERR;

	if ((mr->access_flags & access_flags) != access_flags)
		return IB_WC_LOC_PROT_ERR;

	if (mr->is_dma) {
		pib_debug("pib: Can't use DMA MR in copy_data_with_rkey\n"); /* @todo */
		return IB_WC_LOC_PROT_ERR;
	}

	if (!is_in_mr(mr, address, size))
		return IB_WC_LOC_PROT_ERR;

	if (!check_only) {
		if (mr_copy_data(mr, buffer, address - mr->start, size, 0, 0, direction))
			return IB_WC_LOC_PROT_ERR;
	}

	return IB_WC_SUCCESS;
}


enum ib_wc_status
pib_util_mr_atomic(struct pib_pd *pd, u32 rkey, u64 address, u64 swap, u64 compare, u64 *result, enum pib_mr_direction direction)
{
	struct pib_mr *mr;

	mr = pd->mr_table[(rkey & PIB_MR_INDEX_MASK) >> PIB_MR_INDEX_SHIFT];

	if (!mr)
		return IB_WC_LOC_PROT_ERR;

	if (mr->state != PIB_MR_VALID)
		return IB_WC_LOC_PROT_ERR; /* @todo */

	if (rkey != mr->ib_mr.rkey)
		return IB_WC_LOC_PROT_ERR;

	if ((mr->access_flags & IB_ACCESS_REMOTE_ATOMIC) != IB_ACCESS_REMOTE_ATOMIC)
		return IB_WC_LOC_PROT_ERR;

	if (mr->is_dma || !is_in_mr(mr, address, 8))
		return IB_WC_LOC_PROT_ERR;

	if (mr_copy_data(mr, result, address - mr->start, 8, swap, compare,
			 (direction == PIB_MR_FETCHADD) ? PIB_MR_FETCHADD : PIB_MR_CAS))
		return IB_WC_LOC_PROT_ERR;

	return IB_WC_SUCCESS;
}

static int
mr_copy_data(struct pib_mr *mr, void *buffer, u64 offset, u64 size, u64 swap, u64 compare, enum pib_mr_direction direction)
{
	struct sg_mapping_iter miter;
	struct sg_table *sgt;

	if (mr->state != PIB_MR_VALID)
		return -EPERM;

	if (mr->is_dma) {
		mr_copy_data_sub(buffer, (void*)(uintptr_t)offset, size, swap, compare, direction);
		return 0;
	}

	if (size == 0)
		return 0;

	sgt = &mr->ib_umem->sgt_append.sgt;

	sg_miter_start(&miter, sgt->sgl, sgt->orig_nents,
		       SG_MITER_ATOMIC | (direction == PIB_MR_COPY_FROM ? SG_MITER_FROM_SG : SG_MITER_TO_SG));

	if (sg_miter_skip(&miter, offset + ib_umem_offset(mr->ib_umem)))
		while (size && sg_miter_next(&miter)) {
			u64 range = min_t(u64, miter.length, size);

			size -= range;
			if (mr_copy_data_sub(buffer, miter.addr, range, swap, compare, direction))
				break;
			buffer += range;
		}

	sg_miter_stop(&miter);

	return size ? -EINVAL : 0;
}

static bool
mr_copy_data_sub(void *buffer, void *target_vaddr, u64 range, u64 swap, u64 compare, enum pib_mr_direction direction)
{
	u64 res;

	switch (direction) {

	case PIB_MR_COPY_FROM:
		memcpy(buffer, target_vaddr, range);
		break;
		
	case PIB_MR_COPY_TO:
		memcpy(target_vaddr, buffer, range);
		break;

	case PIB_MR_CAS:
		*(u64*)buffer = atomic64_cmpxchg((atomic64_t*)target_vaddr, compare, swap);
		return true; /* return function */

	case PIB_MR_FETCHADD:
		res = atomic64_add_return(swap, (atomic64_t*)target_vaddr);
		*(u64*)buffer = res - swap;
		return true; /* return function */

	default:
		BUG();
	}

	return false;
}
