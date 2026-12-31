# The driver's names

`internal/hca` has the numbers of commands, registers and events as they go over the bus. Linux's mlx5 driver calls them so, in
`include/linux/mlx5/mlx5_ifc.h` (`MLX5_CMD_OP_...`), `driver.h` (`MLX5_REG_...`) and `device.h` (`MLX5_EVENT_TYPE_...`).

Words of the code, and what the driver calls the thing:

| Here | There | Here | There |
| --- | --- | --- | --- |
| pair | QP | request | WQE |
| shared queue | SRQ, RMP | path | address vector (`ads`, `mlx5_av`) |
| key | mkey | partition | P_Key |
| request that changes a key | UMR | group | MCG |
| domain | PD | set of counters | Q counter |
| block (of a send queue) | WQEBB | receiver, transport interface | TIR, TIS |
| completion | CQE | | |

The kinds of requests, of completions and of segments are in `qp.h` (`MLX5_OPCODE_...`) and `device.h` beside that.

The commands (`command.go`) and the registers of the port (`port.go`) have these names in the code and in the log:
[the list](reference/driver-commands.md).

Events (`objects.go`):

| Code | Name | Code | Name | Code | Name |
| --- | --- | --- | --- | --- | --- |
| `0x00` | COMP | `0x0a` | CMD | `0x11` | WQ_ACCESS_ERROR |
| `0x04` | CQ_ERROR | `0x0d` | NIC_VPORT_CHANGE | `0x13` | SRQ_LAST_WQE |
| `0x09` | PORT_CHANGE | `0x10` | WQ_INVAL_REQ_ERROR | `0x14` | SRQ_RQ_LIMIT |

The abilities in `abilities.go` have the driver's names beside them.

The registers of the firmware (`internal/registers`) have the names of mstflint, which are in its `reg_access/reg_access.c`:
[the list](reference/firmware-registers.md).

Settings (`settings.go`), as mstflint calls them in the table `tlvs` of `mlxconfig/mlxconfig_dbs/mlxconfig_host.db`:

| Class | Number | Name | Class | Number | Name |
| --- | --- | --- | --- | --- | --- |
| 0 | 2 | nv_base_mac_guid | 3 | 405 | nv_rom_boot_conf2 |
| 0 | 3 | nv_base_mac_guid_cap | 3 | 406 | nv_rom_uefi_conf |
| 0 | 128 | nv_global_pci_conf | 3 | 514 | nv_rom_debug_level |
| 0 | 129 | nv_global_pci_cap | 3 | 518 | nv_rom_uefi_debug_level |
| 0 | 257 | nv_rom_cap | 3 | 545 | nv_rom_boot_conf1 |
| 1 | 18 | nv_vpi_link_type | 3 | 546 | nv_rom_ib_boot_conf |
| 1 | 398 | nv_lldp_nb_dcbx | 1 | 400 | nv_keep_link_up |

What goes over the cable can be found in these files of Linux, but for the last two:

| What | Where |
| --- | --- |
| Opcodes of packets (`internal/transport`) | `include/rdma/ib_pack.h` (`IB_OPCODE_...`) |
| Syndromes of an acknowledgement | `drivers/infiniband/sw/rxe/rxe_hdr.h` (`enum aeth_syndrome`) |
| Waits of one that is not ready | `include/rdma/ib_verbs.h` (`enum ib_rnr_timeout`) |
| The invariant CRC (`internal/roce`) | `drivers/infiniband/sw/rxe/rxe_icrc.c` |
| Management of the subnet and of performance | `include/rdma/ib_mad.h`, `ib_smi.h`, `ib_pma.h` |
| The rest of PortInfo: more abilities, faster lanes | `libibmad/fields.c` of rdma-core |
| The commands of a link in software (libhootl's `net/iblink`) | `third-party/pib/pib.h` here (`enum pib_link_cmd`) |

The settings, and the chips' numbers, in `internal/registers` and `internal/cardfile`:

| What | Where |
| --- | --- |
| The computer's mode: `INTERNAL_CPU_MODEL`, `INTERNAL_CPU_OFFLOAD_ENGINE` | mstflint, `mlxconfig/mlxconfig_dbs/mlxconfig_host.db`: `nv_internal_cpu_conf`, `nv_internal_cpu_cap` |
| The chip's number of a family | mstflint, `dev_mgt/tools_dev_types.c` |

The function rshim, in the sources of [its driver](https://github.com/Mellanox/rshim-user-space) of version 2.2.2:

| What | Where |
| --- | --- |
| The registers (`internal/rshim`), which have the driver's names with `BF3_RSH_` | `src/rshim_regs.h` |
| Where the part number is | `src/rshim_pcie.c` (`bf3_rshim_pcie_chan_map`), `src/rshim.h` (`RSHIM_YU_BF3_BOOT_RECORD_OPN`) |
| The key of a reset, and how a stream is pushed and ended | `src/rshim.c` (`rshim_reset_control`, `rshim_boot_open`, `rshim_boot_release`) |
| The pace of the uptime, 200 MHz | `src/rshim_fuse.c` (`BF3_REF_CLK_IN_HZ`) |
| The mode in the second scratchpad | `src/rshim_fuse.c`, where `misc` is read |
| The log's messages | `src/rshim_log.c` |
| The words of the log that end `bfb-install`, in either case: `Rebooting...`, `finished`, `DPU is ready`, `Linux up`, `CRITICAL ERROR` and `In Enhanced NIC mode`. If `mlxconfig` is there and says that the card is in that mode, only the last. With `--runtime` only `Runtime upgrade finished` | `bfb-install` of its `scripts` (`wait_for_update_to_finish`, `check_nic_mode`) |
| Heads of messages, their kinds and their sums (`internal/tmfifo`) | `src/rshim.h` (`rshim_tmfifo_msg_hdr_t`), `src/rshim.c` (`rshim_fifo_ctrl_checksum`) |
| The function's numbers, and the size of its BAR | `src/rshim_pcie.c` |
| The class `0801`, of a controller of DMA | `include/linux/pci_ids.h` of Linux (`PCI_CLASS_SYSTEM_DMA`) |
| The head of an image, its checksum and the images' numbers (`internal/bootstream`) | `mlx-mkbfb` of [bfscripts](https://github.com/Mellanox/bfscripts) |
| An archive behind an initramfs | `Documentation/driver-api/early-userspace/buffer-format.rst` of Linux |

The numbers of devices, in the examples and the tests:

| What | Where |
| --- | --- |
| A vendor and a device: `10de:2330`, a GPU | [pci.ids](https://pci-ids.ucw.cz/), "GH100 [H100 SXM5 80GB]" |
| `15b3:a2dc`, a BlueField-3's network controller | There too, "MT43244 BlueField-3 integrated ConnectX-7 network controller", and the driver's table `mlx5_core_pci_table` in `drivers/net/ethernet/mellanox/mlx5/core/main.c` of Linux |
| The class `0302`, a 3D controller | `include/linux/pci_ids.h` of Linux (`PCI_CLASS_DISPLAY_3D`) |

What the card does was compared with these, by reading them:

| What | Where |
| --- | --- |
| How a port answers without its manager's key, and counts such requests | `drivers/infiniband/hw/qib/qib_mad.c` of Linux |
| By which LID who asked knows an answer | `drivers/infiniband/core/mad.c` and `core/verbs.c` beside it |
| What the driver leaves to the card of a request for counters | `drivers/infiniband/hw/mlx5/mad.c` |
| From which address a connection over Ethernet takes packets | `drivers/infiniband/sw/rxe/rxe_recv.c` |
| Whose protection domain the buffers of a shared queue have | `siw_qp_rx.c`, `rdmavt/qp.c` and `rxe_resp.c`, below `drivers/infiniband/sw` |

And the tests have from elsewhere:

| What | Where |
| --- | --- |
| Hashes that spread flows, for given addresses, ports and key | The verification suite that Microsoft gives for receive side scaling (RSS) |
| The longest frame that a driver has cut into segments | `GSO_MAX_SIZE` in `include/linux/netdevice.h` of Linux |
| Two frames of RoCE with their checksums | Sent by Linux's `rdma_rxe` |
