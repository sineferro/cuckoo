# The data path

How data goes through the card beside QEMU. [Architecture](architecture.md) has the packages.

## Who does what

- **For each function a goroutine** serves its vfio-user socket: accesses of the configuration space and the BAR, the mapping of
  the machine's memory, resets and snapshots, one message after the other.
- **The worker**, one for the whole adapter, does what a driver asks for, and all that comes off the cable. When a function is
  to stand still, the goroutine that wants it so does the rest of what was asked for, while the worker waits. A fault is set by
  the goroutine of a call of the operator API in the same way.
- **For the cable two goroutines**: one takes frames in, and one sends.

- **The function rshim** has a goroutine that serves its socket, one for what comes from the computer's network and for the end of
  a stream, and one each for the console and the log. Its frames go past the adapter, over a cable of their own.

## A frame that leaves

1. The driver writes a request into a send queue in its own memory, and rings a doorbell in the BAR.
2. QEMU passes the write on. The server gives it to the function, which leaves a note for the worker and is done.
3. The worker reads how far the driver is, and then each request, from the machine's memory. That is mapped into the program, so
   nobody is asked.
4. It gathers the frame from where the request says, by memory keys, and does what the driver left to the card: a tag, the
   checksums, or cutting it into pieces.
5. The flow tables of the switch between functions say where it goes: to other functions, to the port, or nowhere. Without
   tables a frame of a function goes to the port.
6. The cable has a queue. A goroutine takes frames from there and sends each as one message. It waits a little for another end
   that is slow. What is not taken is lost, and counted.
7. The worker writes a completion into the machine's memory. If the driver has asked for it, an event goes into an event queue
   and raises an interrupt, which is a write to an eventfd.

The worker does at most 64 requests of a queue or 16 packets of a queue pair before others have their turn, and stops while the
cable's queue is more than half full. The function that filled it is behind the others the next time.

An InfiniBand port whose switch has a limit also needs a credit for each packet, which `fits` looks at before the packet is made.
Without one the queue pair keeps it, and has the rest of its turn when there are more credits. All others whose packets leave the
port wait behind it.

On [a card with a computer](guides/bluefield.md) the cable of step 6 is one inside the program, and its other end is the cable of
another adapter, which the computer's machine has. So each frame of the server's goes through this list twice, with that machine's
kernel between.

## A frame that comes

1. A goroutine reads it from the socket, and waits while the card is busy. So frames wait in the kernel then, where the other end
   notices.
2. The worker drops it if the link is down or it is longer than the port's MTU, and counts it.
3. The switch's tables say which functions have it. Without tables it is the physical one.
4. Packets of RDMA go to their queue pair. All else runs through the function's own flow tables to a receiver, whose hash chooses
   a receive queue.
5. The worker copies the frame into the buffers of the next request there, and writes a completion. Without a request the frame
   is lost, and a counter tells if the driver has given the queue a set of them, as Linux's does.

## Where it is in the code

The functions of `internal/hca`, in their order. A frame of Ethernet leaves by six, and comes in by six.

| Leaving | It does | Coming | It does |
| --- | --- | --- | --- |
| `transmit` | takes requests from a send queue | `arrive` | takes a frame off the cable |
| `send` | gathers the frame of one | `route` | runs it through the switch's tables |
| `leave` | gives it to the function itself or to the switch | `pass` | gives it to a function whose link is up |
| `route` | runs it through the switch's tables | `deliver` | runs it through the function's own tables, or gives it to RDMA |
| `pass` | gives it to the port or to a function | `fill` | takes a request from the receive queue |
| `put` | gives it to the cable, or delays or loses it | `scatter` | copies it into the buffers |

For both `complete` then writes the completion. A packet of RDMA leaves a queue pair by `radiate` on Ethernet, which goes on at
`route`, and by `launch` on InfiniBand. There a packet comes in by `hear`.

## RDMA

A queue pair sends and receives by `internal/transport`. On Ethernet its packets are in UDP, with the headers of
`internal/roce`, and go through the switch between functions like any frame. On InfiniBand they have those of
`internal/infiniband`, and go to the switch at the other end of the cable. What is for one of the port's own addresses, or for
a group, the card gives itself, as no switch gives it back.

On Ethernet, who takes a packet only notes what it owes, and the worker sends that when the pair has its turn. So a packet may
go from one function to several without a copy: nobody builds another in the same room meanwhile. An InfiniBand port may answer a
manager at once, and what it hears is always a copy.

## Commands and tools

The driver's commands go through a queue in its memory too, and the worker does them. Firmware tools take another way: the
vendor's capability in the configuration space, or a command that passes a register on. Both end at the registers of the
management side, and from there in the flash.

## A snapshot

1. The server finishes what the function was asked for, or for half a second at most what it has to send, and has it stand still.
   What is left is saved, and sent later. Frames that come then wait in the card or in the kernel, but for [one that comes at
   that very moment](next.md#known-limits).
2. It saves the function: its configuration space, the adapter's part, and with the physical function what all share, the flash
   with its images too.
3. A machine that is loaded gives this to a server with the same card file. A state of another card, function or version is
   refused.

What the state holds changes with the program: [implementation notes](implementation-notes.md#the-state-of-a-snapshot).
