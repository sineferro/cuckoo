/*
 * wire_test.c - What pib_wire.h takes and refuses, without a kernel: make test-pib in cuckoo's own directory
 *
 * Copyright (c) 2026 Nick Cammorato
 * Part of cuckoo's changes to pib, 2026.
 *
 * This code is licenced under the GPL version 2 or BSD license.
 */
#include <endian.h>
#include <stdbool.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

typedef uint8_t u8, __u8;
typedef uint16_t u16, __be16;
typedef uint32_t u32, __u32, __be32;
typedef uint64_t u64, __u64, __be64;
typedef int32_t s32;
#define cpu_to_be16 htobe16
#define cpu_to_be32 htobe32
#define cpu_to_be64 htobe64
#define be16_to_cpu be16toh

#include "../pib_packet.h"

static int failed;

#define CHECK(is, ...) do { \
	if (!(is)) { \
		failed++; \
		printf("line %d: ", __LINE__); \
		printf(__VA_ARGS__); \
		printf("\n"); \
	} \
} while (0)

/* A datagram of just its size, so that a sanitizer sees a read behind it */
static u8 *datagram(int size, int words, int lnh, int lver, int pad)
{
	u8 *b = calloc(1, size ? size : 1);
	u8 head[8] = { 0, 2, lver, lnh, 0, 1, (words >> 8) & 7, words & 0xFF };
	int bth = 8 + (lnh == 3 ? 40 : 0);

	memcpy(b, head, size < 8 ? size : 8);
	if (size >= bth + 2)
		b[bth + 1] = pad << 4;
	return b;
}

static void parse(void)
{
	static const struct {
		const char *what;
		int size, words, lnh, lver, pad;
		enum pib_wire_kind kind;
		int payload, left;	/* where it begins, and its size */
	} all[] = {
		{ "a link command",		 20,  3, 0, 0, 0, PIB_WIRE_LINK,    8,   4 },
		{ "without a GRH",		 88, 20, 2, 0, 0, PIB_WIRE_IBA,    20,  56 },
		{ "with a GRH",			128, 30, 3, 0, 0, PIB_WIRE_IBA,    60,  56 },
		{ "with padding",		 88, 20, 2, 0, 3, PIB_WIRE_IBA,    20,  53 },
		{ "nothing after the BTH",	 32,  6, 2, 0, 0, PIB_WIRE_IBA,    20,   0 },
		{ "the VL is not the version",	 88, 20, 2, 0xF0, 0, PIB_WIRE_IBA, 20,  56 },
		{ "the longest",	       8196, 2047, 2, 0, 0, PIB_WIRE_IBA,  20, 8164 },
		{ "empty",			  0,  0, 0, 0, 0, PIB_WIRE_BROKEN, 0, 0 },
		{ "the footer alone",		  8,  0, 0, 0, 0, PIB_WIRE_BROKEN, 0, 0 },
		{ "a part of the LRH",		 12,  1, 0, 0, 0, PIB_WIRE_BROKEN, 0, 0 },
		{ "more than it says",		 88, 19, 2, 0, 0, PIB_WIRE_BROKEN, 0, 0 },
		{ "less than it says",		 88, 21, 2, 0, 0, PIB_WIRE_BROKEN, 0, 0 },
		{ "another version",		 88, 20, 2, 1, 0, PIB_WIRE_FOREIGN, 0, 0 },
		{ "another version, of another size", 88, 21, 2, 1, 0, PIB_WIRE_FOREIGN, 0, 0 },
		{ "IPv6 without a BTH",		 88, 20, 1, 0, 0, PIB_WIRE_BROKEN, 0, 0 },
		{ "a part of the GRH",		 52, 11, 3, 0, 0, PIB_WIRE_BROKEN, 0, 0 },
		{ "a GRH and a part of the BTH", 64, 14, 3, 0, 0, PIB_WIRE_BROKEN, 0, 0 },
		{ "a part of the BTH",		 24,  4, 2, 0, 0, PIB_WIRE_BROKEN, 0, 0 },
		{ "no ICRC",			 28,  5, 2, 0, 0, PIB_WIRE_BROKEN, 0, 0 },
		{ "padding that is not there",	 32,  6, 2, 0, 1, PIB_WIRE_BROKEN, 0, 0 },
	};
	struct pib_wire w;
	size_t i;

	for (i = 0; i < sizeof(all) / sizeof(all[0]); i++) {
		u8 *b = datagram(all[i].size, all[i].words, all[i].lnh, all[i].lver, all[i].pad);
		enum pib_wire_kind kind = pib_wire_parse(b, all[i].size, &w);

		CHECK(kind == all[i].kind, "%s: %d", all[i].what, kind);
		if (kind == PIB_WIRE_LINK || kind == PIB_WIRE_IBA)
			CHECK((u8 *)w.payload - b == all[i].payload && w.size == all[i].left && (u8 *)w.lrh == b &&
			      !w.grh == (all[i].lnh != 3) && !w.bth == (all[i].lnh == 0),
			      "%s: %d bytes from %d on", all[i].what, w.size, (int)((u8 *)w.payload - b));
		free(b);
	}
}

/* Whatever comes, what is said to be there is inside of it */
static void noise(void)
{
	struct pib_wire w;
	int i, k;

	srand(1);
	for (i = 0; i < 1000000; i++) {
		int size = rand() % 160;
		u8 *b = malloc(size ? size : 1);

		for (k = 0; k < size; k++)
			b[k] = rand();
		if (size > 8 && rand() % 8) {
			b[2] &= 0xF0;
			b[6] = 0;
			b[7] = (size - 8) / 4;
		}
		enum pib_wire_kind kind = pib_wire_parse(b, size, &w);

		if (kind == PIB_WIRE_LINK || kind == PIB_WIRE_IBA)
			CHECK(w.size >= 0 && (u8 *)w.payload >= b + 8 && (u8 *)w.payload + w.size <= b + size - 8,
			      "noise of %d bytes", size);
		free(b);
	}
}

static void rest(void)
{
	static const struct { u16 a, b; bool match; } keys[] = {
		{ 0xFFFF, 0xFFFF, true }, { 0xFFFF, 0x7FFF, true }, { 0x7FFF, 0xFFFF, true }, { 0x7FFF, 0x7FFF, false },
		{ 0x8001, 0x8002, false }, { 0x8001, 0x0001, true }, { 0x8000, 0x8000, false }, { 0, 0, false },
	};
	static const struct { u32 psn, base; s32 diff; } psns[] = {
		{ 5, 5, 0 }, { 6, 5, 1 }, { 5, 6, -1 }, { 0, 0xFFFFFF, 1 }, { 0xFFFFFF, 0, -1 }, { 0x7FFFFF, 0, 0x7FFFFF },
	};
	/* 1 Down, 2 Init, 3 Armed, 4 Active; 0 is no change asked for */
	static const struct { bool connected; u8 now, wanted, next; } states[] = {
		{ true, 2, 3, 3 }, { true, 3, 4, 4 }, { true, 2, 4, 2 }, { true, 4, 3, 4 }, { true, 4, 0, 4 }, { true, 4, 2, 4 },
		{ true, 4, 1, 2 }, { true, 2, 7, 2 }, { false, 1, 1, 1 }, { false, 1, 3, 1 }, { false, 1, 4, 1 },
	};
	size_t i;

	for (i = 0; i < sizeof(keys) / sizeof(keys[0]); i++)
		CHECK(pib_pkey_match(htobe16(keys[i].a), htobe16(keys[i].b)) == keys[i].match, "keys %zu", i);
	for (i = 0; i < sizeof(psns) / sizeof(psns[0]); i++)
		CHECK(pib_psn_diff(psns[i].psn, psns[i].base) == psns[i].diff, "PSNs %zu", i);
	for (i = 0; i < sizeof(states) / sizeof(states[0]); i++)
		CHECK(pib_next_port_state(states[i].connected, states[i].now, states[i].wanted) == states[i].next, "states %zu", i);
}

/* When a card whose link is up asks again, by what came and the seconds until it is looked at */
static void silence(void)
{
	static const struct {
		const char *what;
		const char *came;	/* c is a CONNECT that is sent, a an ACK that comes, one each second */
		int after;
		bool lost;
	} all[] = {
		{ "a switch that says it once",			"ca",	  1000, false },
		{ "one that repeats it, a moment ago",		"caa",	     2, false },
		{ "one that repeats it, and is gone",		"caa",	     3, true },
		{ "a card that has asked, and no answer",	"caac",	     3, true },
		{ "one that repeats it is back",		"caaca",  1000, false },
		{ "and repeats it, and is gone again",		"caacaa",    3, true },
		{ "two answers of one that says it once",	"ccaaca", 1000, false },
		{ "nothing came yet",				"c",	  1000, false },
	};
	const unsigned long hz = 100;
	size_t i;

	for (i = 0; i < sizeof(all) / sizeof(all[0]); i++) {
		struct pib_link_watch w = { 0 };
		unsigned long now = -2 * hz;	/* so that it goes round */
		const char *c;

		for (c = all[i].came; *c; c++) {
			now += hz;
			if (*c == 'c')
				pib_link_asks(&w);
			else
				pib_link_acked(&w, now);
		}
		if (c[-1] == 'c')		/* the time is that since the last ACK */
			now -= hz;
		CHECK(pib_link_is_lost(&w, now + all[i].after * hz, hz) == all[i].lost, "%s", all[i].what);
	}
}

/* What a datagram is, in the words of the file that this driver, the card of cuckoo and their switch have in common */
static void describe(char *is, size_t room, u8 *b, int size)
{
	struct pib_wire w;
	u64 guid, total;
	u32 cmd;

	snprintf(is, room, "none");
	switch (pib_wire_parse(b, size, &w)) {
	case PIB_WIRE_FOREIGN:
		snprintf(is, room, "another version");
		break;
	case PIB_WIRE_LINK:
		cmd = be32toh(((struct pib_packet_link *)w.payload)->cmd);
		memcpy(&guid, b + size - 8, 8);
		if ((cmd == 6 || cmd == 7) && w.size == sizeof(struct pib_packet_link) + 8) {	/* which the driver passes over */
			memcpy(&total, (u8 *)w.payload + sizeof(struct pib_packet_link), 8);
			snprintf(is, room, "command %x bytes %016llx guid %016llx", cmd, (unsigned long long)be64toh(total),
				 (unsigned long long)be64toh(guid));
			break;
		}
		if (w.size != sizeof(struct pib_packet_link) || cmd < 1 || cmd > 5)
			break;
		snprintf(is, room, "command %x guid %016llx", cmd, (unsigned long long)be64toh(guid));
		break;
	case PIB_WIRE_IBA:
		memcpy(&guid, b + size - 8, 8);
		snprintf(is, room, "packet to %04x from %04x key %04x pair %06x guid %016llx", be16toh(w.lrh->dlid),
			 be16toh(w.lrh->slid), be16toh(w.bth->pkey), be32toh(w.bth->destQP), (unsigned long long)be64toh(guid));
		break;
	case PIB_WIRE_BROKEN:
		break;
	}
}

static void shared(const char *path)
{
	char line[256], name[128] = "", want[128] = "", is[128];
	u8 b[8196], link[12];
	int size = 0, records = 0, commands = 0;
	FILE *file = fopen(path, "r");
	bool more;

	if (!file) {
		perror(path);
		exit(1);
	}
	do {
		unsigned int byte;
		const char *at;

		more = fgets(line, sizeof(line), file);
		if (more && line[0] != '\n') {
			sscanf(line, "name: %127[^\n]", name);
			sscanf(line, "is: %127[^\n]", want);
			if (!strncmp(line, "hex: ", 5))
				for (at = line + 5; size < (int)sizeof(b) && sscanf(at, "%2x", &byte) == 1; at += 2)
					b[size++] = byte;
			continue;
		}
		if (!size)
			continue;
		records++;
		describe(is, sizeof(is), b, size);
		CHECK(!strcmp(is, want), "%s: it is \"%s\", not \"%s\"", name, is, want);
		if (!strncmp(want, "command", 7) && !strstr(want, "bytes")) {
			commands++;
			memset(link, 0xAA, sizeof(link));
			pib_wire_link(link, commands);
			CHECK(size == 20 && !memcmp(link, b, sizeof(link)), "%s: it is written in another way", name);
		}
		size = 0;
	} while (more);
	fclose(file);
	CHECK(records == 23 && commands == 5, "%d datagrams, and %d commands", records, commands);
}

/* What to add goes where a compare-and-swap has what to swap in, and the card beside QEMU and rdma_rxe look for it there */
static void operands(void)
{
	static const u8 add[16] = { [7] = 5 }, swap[16] = { [7] = 9, [15] = 5 };
	struct pib_packet_atomiceth h;

	memset(&h, 0xAA, sizeof(h));
	pib_wire_atomic(&h, false, 5, 9);
	CHECK(!memcmp((u8 *)&h + 12, add, 16), "what to add is elsewhere");
	pib_wire_atomic(&h, true, 5, 9);
	CHECK(!memcmp((u8 *)&h + 12, swap, 16), "what to swap or to compare with is elsewhere");
}

int main(int argc, char **argv)
{
	if (argc != 2) {
		fprintf(stderr, "usage: wire_test datagrams.txt\n");
		return 2;
	}
	shared(argv[1]);
	parse();
	noise();
	rest();
	silence();
	operands();
	printf("wire_test: %d failed\n", failed);
	return !!failed;
}
