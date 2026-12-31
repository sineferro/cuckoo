# Changed for cuckoo, 2026: README.md, two directories up, says what.
TARGET=pibnetd
OBJS=main.o smp.o perf.o logger.o
CFLAGS=-g -Wall

ALL: $(TARGET)

pibnetd: $(OBJS)
	gcc $(CFLAGS) $^ -o $@

clean:
	rm -f $(TARGET) $(OBJS)

.PHONY: clean
