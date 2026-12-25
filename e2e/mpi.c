// SPDX-License-Identifier: Apache-2.0
// An MPI program that looks at every byte it gets, of all lengths and in all the ways that a library may choose to send them.
// mpi [longest [file]] does it once, or as long as there is such a file where the first one is.
#include <mpi.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <unistd.h>

enum { window = 16 };
static int me, all;

static uint8_t mark(int from, int to, size_t size, int round, size_t i) {
	uint32_t x = (from * 7919u + to * 104729u + size * 31u + round) * 2654435761u + i * 2246822519u;
	return x >> 24 ^ i >> 3;
}

static void fill(uint8_t *b, int to, size_t size, int round) {
	for (size_t i = 0; i < size; i++)
		b[i] = mark(me, to, size, round, i);
}

static void check(const char *what, const uint8_t *b, int from, size_t size, int round) {
	for (size_t i = 0; i < size; i++)
		if (b[i] != mark(from, me, size, round, i)) {
			printf("%s: %d of %d, round %d: byte %zu of %zu is wrong\n", what, me, all, round, i, size);
			fflush(stdout);
			MPI_Abort(MPI_COMM_WORLD, 3);
		}
}

static uint8_t *room(size_t size) {
	uint8_t *b = calloc(size, 1);
	if (!b)
		MPI_Abort(MPI_COMM_WORLD, 4);
	return b;
}

// Everybody sends to everybody, of whom half the time some ask for it too late.
static void exchange(size_t size, int round) {
	int ways = all * window;
	MPI_Request *r = malloc(2 * ways * sizeof *r);
	uint8_t *in = room(ways * size), *out = room(ways * size);
	for (int i = 0; i < ways; i++)
		fill(out + i * size, i % all, size, round + i);
	for (int late = 0; late < 2; late++) {
		int n = 0;
		if (late)
			for (int i = 0; i < ways; i++)
				MPI_Isend(out + i * size, size, MPI_BYTE, i % all, i / all, MPI_COMM_WORLD, &r[n++]);
		for (int i = 0; i < ways; i++)
			MPI_Irecv(in + i * size, size, MPI_BYTE, i % all, i / all, MPI_COMM_WORLD, &r[n++]);
		if (!late)
			for (int i = 0; i < ways; i++)
				MPI_Isend(out + i * size, size, MPI_BYTE, i % all, i / all, MPI_COMM_WORLD, &r[n++]);
		MPI_Waitall(n, r, MPI_STATUSES_IGNORE);
		for (int i = 0; i < ways; i++)
			check("a message", in + i * size, i % all, size, round + i - i % all + me);
	}
	free(r), free(in), free(out);
}

static void together(size_t size, int round) {
	uint8_t *in = room(all * size), *out = room(all * size);
	for (int i = 0; i < all; i++)
		fill(out + i * size, i, size, round);
	MPI_Alltoall(out, size, MPI_BYTE, in, size, MPI_BYTE, MPI_COMM_WORLD);
	for (int i = 0; i < all; i++)
		check("alltoall", in + i * size, i, size, round);
	size_t n = (size + 7) / 8;
	int64_t *x = (int64_t *)room(n * 8), *sum = (int64_t *)room(n * 8);
	for (size_t i = 0; i < n; i++)
		x[i] = (int64_t)(i + round) * (me + 1);
	MPI_Allreduce(x, sum, n, MPI_INT64_T, MPI_SUM, MPI_COMM_WORLD);
	for (size_t i = 0; i < n; i++)
		if (sum[i] != (int64_t)(i + round) * all * (all + 1) / 2) {
			printf("allreduce: %d of %d: number %zu of %zu is wrong\n", me, all, i, n);
			fflush(stdout);
			MPI_Abort(MPI_COMM_WORLD, 3);
		}
	free(in), free(out), free(x), free(sum);
}

// Puts, gets and atomics in the memory of the next one.
static void aside(size_t size, int round) {
	int next = (me + 1) % all, before = (me + all - 1) % all;
	uint8_t *mine, *b = room(size), *back = room(size);
	int64_t *counter, one = 1, was, seen = -1, wrong = 0;
	MPI_Win w, c;
	MPI_Win_allocate(size, 1, MPI_INFO_NULL, MPI_COMM_WORLD, &mine, &w);
	MPI_Win_allocate(sizeof *counter, 1, MPI_INFO_NULL, MPI_COMM_WORLD, &counter, &c);
	*counter = 0;
	MPI_Barrier(MPI_COMM_WORLD);
	MPI_Win_lock_all(0, w), MPI_Win_lock_all(0, c);
	fill(b, next, size, round);
	MPI_Put(b, size, MPI_BYTE, next, 0, size, MPI_BYTE, w);
	MPI_Win_flush(next, w);
	MPI_Get(back, size, MPI_BYTE, next, 0, size, MPI_BYTE, w);
	MPI_Win_flush(next, w);
	for (size_t i = 0; i < size; i++)
		wrong += back[i] != b[i];
	for (int i = 0; i < 50; i++) {
		MPI_Fetch_and_op(&one, &was, MPI_INT64_T, 0, 0, MPI_SUM, c);
		MPI_Win_flush(0, c);
		wrong += was <= seen;
		seen = was;
	}
	MPI_Barrier(MPI_COMM_WORLD);
	int64_t none = 0, end;
	MPI_Fetch_and_op(&none, &end, MPI_INT64_T, 0, 0, MPI_NO_OP, c);
	MPI_Win_flush(0, c);
	wrong += end != 50 * all;
	MPI_Win_unlock_all(w), MPI_Win_unlock_all(c);
	MPI_Barrier(MPI_COMM_WORLD);
	check("a put", mine, before, size, round);
	if (wrong) {
		printf("one side: %d of %d: %lld are wrong, and the count is %lld\n", me, all, (long long)wrong, (long long)end);
		fflush(stdout);
		MPI_Abort(MPI_COMM_WORLD, 3);
	}
	MPI_Win_free(&w), MPI_Win_free(&c);
	free(b), free(back);
}

static void rates(size_t longest) {
	uint8_t *b = room(longest * window), ack;
	MPI_Request r[window];
	for (size_t size = 1; size <= longest; size = size < longest && size * 64 > longest ? longest : size * 64) {
		int n = size < 1 << 16 ? 2000 : 20;
		MPI_Barrier(MPI_COMM_WORLD);
		double t = MPI_Wtime();
		for (int i = 0; i < n && me < 2; i++) {
			if (me == i % 2)
				MPI_Send(b, size, MPI_BYTE, !me, 0, MPI_COMM_WORLD);
			else
				MPI_Recv(b, size, MPI_BYTE, !me, 0, MPI_COMM_WORLD, MPI_STATUS_IGNORE);
		}
		double way = (MPI_Wtime() - t) / n;
		MPI_Barrier(MPI_COMM_WORLD);
		t = MPI_Wtime();
		for (int i = 0; i < n / 4 && me < 2; i++) {
			for (int k = 0; k < window; k++)
				if (me)
					MPI_Irecv(b + k * size, size, MPI_BYTE, 0, 0, MPI_COMM_WORLD, &r[k]);
				else
					MPI_Isend(b + k * size, size, MPI_BYTE, 1, 0, MPI_COMM_WORLD, &r[k]);
			MPI_Waitall(window, r, MPI_STATUSES_IGNORE);
		}
		if (me == 1)
			MPI_Send(&ack, 1, MPI_BYTE, 0, 1, MPI_COMM_WORLD);
		if (me == 0) {
			MPI_Recv(&ack, 1, MPI_BYTE, 1, 1, MPI_COMM_WORLD, MPI_STATUS_IGNORE);
			printf("rate %zu bytes: %.1f us, %.1f MB/s\n", size, way * 1e6, n / 4 * window * size / (MPI_Wtime() - t) / 1e6);
		}
	}
	free(b);
}

int main(int c, char **v) {
	MPI_Init(&c, &v);
	MPI_Comm_rank(MPI_COMM_WORLD, &me);
	MPI_Comm_size(MPI_COMM_WORLD, &all);
	size_t longest = c > 1 ? strtoul(v[1], 0, 0) : 4 << 20;
	int more = 1;
	for (int round = 0; more; round++) {
		for (size_t size = 1; size <= longest; size = size < 4096 ? size * 2 + size % 3 : size * 4) {
			if (size <= 1 << 18)
				exchange(size, round);
			together(size, round);
			if (size == 1 || size > longest / 5)
				aside(size, round);
		}
		more = c > 2 && !access(v[2], F_OK);
		MPI_Bcast(&more, 1, MPI_INT, 0, MPI_COMM_WORLD);
		if (!me && c > 2)
			printf("round %d is right\n", round), fflush(stdout);
	}
	rates(longest);
	if (!me)
		printf("all right with %d\n", all);
	MPI_Finalize();
}
