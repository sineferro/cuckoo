/*
 * pib_wire.h - What a packet has to be before the rest of the driver looks at it
 *
 * Copyright (c) 2026 Nick Cammorato
 * Part of cuckoo's changes to pib, 2026.
 *
 * This code is licenced under the GPL version 2 or BSD license.
 *
 * It needs no kernel, so that test/wire_test.c can run it.
 */
#ifndef PIB_WIRE_H
#define PIB_WIRE_H

#define PIB_GRH_SIZE	40
#define PIB_ICRC_SIZE	4

/* Of the format, in the low four bits of vl_lver. It goes up when an older reader would take something for what it is not. */
#define PIB_WIRE_VERSION 0

enum pib_wire_kind {
	PIB_WIRE_BROKEN,
	PIB_WIRE_FOREIGN,	/* of another version, so that nobody knows what else is in it */
	PIB_WIRE_LINK,	/* between a card and its switch: only lrh, payload and size are set */
	PIB_WIRE_IBA,
};

struct pib_wire {
	struct pib_packet_lrh  *lrh;
	void		       *grh;	/* or NULL */
	struct pib_packet_bth  *bth;
	void		       *payload; /* after the BTH, and without padding and ICRC */
	int			size;
};

/* size is that of the datagram, with the footer */
static inline enum pib_wire_kind pib_wire_parse(void *buffer, int size, struct pib_wire *w)
{
	u8 lnh;

	memset(w, 0, sizeof(*w));

	size -= (int)sizeof(union pib_packet_footer);
	if (size < (int)sizeof(*w->lrh))
		return PIB_WIRE_BROKEN;

	w->lrh = buffer;
	if ((w->lrh->vl_lver & 0xF) != PIB_WIRE_VERSION)
		return PIB_WIRE_FOREIGN;
	if (pib_packet_lrh_get_pktlen(w->lrh) * 4 != size)
		return PIB_WIRE_BROKEN;
	buffer += sizeof(*w->lrh);
	size   -= sizeof(*w->lrh);

	lnh = w->lrh->sl_rsv_lnh & 0x3;
	if (lnh == 0) {
		w->payload = buffer;
		w->size    = size;
		return PIB_WIRE_LINK;
	}
	if (lnh == 1)
		return PIB_WIRE_BROKEN;

	if (lnh == 3) {
		if (size < PIB_GRH_SIZE)
			return PIB_WIRE_BROKEN;
		w->grh  = buffer;
		buffer += PIB_GRH_SIZE;
		size   -= PIB_GRH_SIZE;
	}

	if (size < (int)sizeof(*w->bth))
		return PIB_WIRE_BROKEN;
	w->bth  = buffer;
	buffer += sizeof(*w->bth);
	size   -= sizeof(*w->bth);

	size -= pib_packet_bth_get_padcnt(w->bth) + PIB_ICRC_SIZE;
	if (size < 0)
		return PIB_WIRE_BROKEN;

	w->payload = buffer;
	w->size    = size;
	return PIB_WIRE_IBA;
}

/* Writes a command of the link, but for the footer */
static inline void pib_wire_link(void *buffer, u32 cmd)
{
	struct pib_packet_lrh *lrh = buffer;
	struct pib_packet_link *link = buffer + sizeof(*lrh);

	memset(lrh, 0, sizeof(*lrh));
	lrh->dlid    = cpu_to_be16(0xFFFF);
	lrh->slid    = cpu_to_be16(0xFFFF);
	lrh->vl_lver = PIB_WIRE_VERSION;
	link->cmd    = cpu_to_be32(cmd);
	pib_packet_lrh_set_pktlen(lrh, (sizeof(*lrh) + sizeof(*link)) / 4);
}

/* The operands of an atomic, from those that a program gives: only a compare-and-swap has something to compare with */
static inline void pib_wire_atomic(struct pib_packet_atomiceth *h, bool compares, u64 compare_add, u64 swap)
{
	h->swap_dt = cpu_to_be64(compares ? swap : compare_add);
	h->cmp_dt  = cpu_to_be64(compares ? compare_add : 0);
}

/* The same partition, and not two limited members (IBA Spec. Vol.1 10.9.3) */
static inline bool pib_pkey_match(__be16 a, __be16 b)
{
	return (a & cpu_to_be16(0x7FFF)) && !((a ^ b) & cpu_to_be16(0x7FFF)) && ((a | b) & cpu_to_be16(0x8000));
}

/* How far psn is after base, in their 24 bits */
static inline s32 pib_psn_diff(u32 psn, u32 base)
{
	return (s32)((psn - base) << 8) >> 8;
}

/* What a port is in after a manager asked for a state (IBA Spec. Vol.1 14.2.5.6). It cannot ask for Init. */
static inline u8 pib_next_port_state(bool connected, u8 now, u8 wanted)
{
	if (!connected)
		return now;
	if (wanted == 1)			/* Down: the link trains again, at once */
		return 2;
	if (wanted == 3 && now == 2)		/* Init to Armed */
		return 3;
	if (wanted == 4 && now == 3)		/* Armed to Active */
		return 4;
	return now;
}

#define PIB_LINK_SILENCE	3	/* seconds */

/*
 * Whether the switch is still there. Only one that says CONNECT_ACK again and again without being asked can be missed, and one
 * that does not may take a CONNECT for a card that was reset.
 */
struct pib_link_watch {
	bool		asked;		/* by a CONNECT that has no answer yet */
	bool		repeats;
	unsigned long	heard;		/* the last CONNECT_ACK, in jiffies */
};

static inline void pib_link_asks(struct pib_link_watch *w)
{
	w->asked = true;
}

static inline void pib_link_acked(struct pib_link_watch *w, unsigned long now)
{
	w->repeats = !w->asked;
	w->asked   = false;
	w->heard   = now;
}

static inline bool pib_link_is_lost(const struct pib_link_watch *w, unsigned long now, unsigned long hz)
{
	return w->repeats && (long)(now - w->heard) >= (long)(PIB_LINK_SILENCE * hz);
}

#endif /* PIB_WIRE_H */
