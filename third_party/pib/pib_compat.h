/*
 * pib_compat.h - Differences between kernels
 *
 * Copyright (c) 2026 Nick Cammorato
 * Part of cuckoo's changes to pib, 2026.
 *
 * This code is licenced under the GPL version 2 or BSD license.
 */
#ifndef PIB_COMPAT_H
#define PIB_COMPAT_H

#include <linux/version.h>
#include <linux/timer.h>
#include <rdma/ib_verbs.h>

/* Which later changes a RHEL 10 has was not looked at. Without this it would be taken for the newest RHEL 9. */
#if defined(RHEL_RELEASE_CODE)
#if RHEL_RELEASE_CODE >= RHEL_RELEASE_VERSION(10, 0)
#error "pib is for RHEL 9, and not for RHEL 10"
#endif
#endif

/* In RHEL 9.rhel, or in Linux a.b */
#if defined(RHEL_RELEASE_CODE)
#define PIB_KERNEL(rhel, a, b)	(RHEL_RELEASE_CODE >= RHEL_RELEASE_VERSION(9, rhel))
#else
#define PIB_KERNEL(rhel, a, b)	(LINUX_VERSION_CODE >= KERNEL_VERSION(a, b, 0))
#endif

#if PIB_KERNEL(5, 6, 11)
#define PIB_CREATE_CQ_ARG	struct uverbs_attr_bundle *attrs
#else
#define PIB_CREATE_CQ_ARG	struct ib_udata *udata
#endif

/* A comma of its own, as the argument is not there before */
#if PIB_KERNEL(7, 6, 17)
#define PIB_DMAH_ARG	struct ib_dmah *dmah,
#else
#define PIB_DMAH_ARG
#endif

#if PIB_KERNEL(99, 6, 19)
#define PIB_BIND_ADDR	struct sockaddr_unsized
#else
#define PIB_BIND_ADDR	struct sockaddr
#endif

#if LINUX_VERSION_CODE >= KERNEL_VERSION(6, 2, 0)
#define pib_timer_delete_sync	timer_delete_sync
#else
#define pib_timer_delete_sync	del_timer_sync
#endif

#if PIB_KERNEL(99, 7, 2)
#define PIB_UMEM_GET	ib_umem_get_va
#else
#define PIB_UMEM_GET	ib_umem_get
#endif

#endif /* PIB_COMPAT_H */
