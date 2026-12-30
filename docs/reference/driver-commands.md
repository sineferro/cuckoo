<!-- Generated from the code by make reference. Do not edit. -->

# The driver's commands

Those that the card knows, by the names that Linux's driver has for them ([where](../names.md)).
Any other is refused, and named once in the log.

| Code | Name |
| --- | --- |
| `0x100` | QUERY_HCA_CAP |
| `0x101` | QUERY_ADAPTER |
| `0x102` | INIT_HCA |
| `0x103` | TEARDOWN_HCA |
| `0x104` | ENABLE_HCA |
| `0x105` | DISABLE_HCA |
| `0x107` | QUERY_PAGES |
| `0x108` | MANAGE_PAGES |
| `0x109` | SET_HCA_CAP |
| `0x10a` | QUERY_ISSI |
| `0x10b` | SET_ISSI |
| `0x200` | CREATE_MKEY |
| `0x202` | DESTROY_MKEY |
| `0x301` | CREATE_EQ |
| `0x302` | DESTROY_EQ |
| `0x303` | QUERY_EQ |
| `0x400` | CREATE_CQ |
| `0x401` | DESTROY_CQ |
| `0x402` | QUERY_CQ |
| `0x500` | CREATE_QP |
| `0x501` | DESTROY_QP |
| `0x502` | RST2INIT_QP |
| `0x503` | INIT2RTR_QP |
| `0x504` | RTR2RTS_QP |
| `0x505` | RTS2RTS_QP |
| `0x507` | 2ERR_QP |
| `0x50a` | 2RST_QP |
| `0x50b` | QUERY_QP |
| `0x50d` | MAD_IFC |
| `0x50e` | INIT2INIT_QP |
| `0x705` | CREATE_XRC_SRQ |
| `0x706` | DESTROY_XRC_SRQ |
| `0x707` | QUERY_XRC_SRQ |
| `0x708` | ARM_XRC_SRQ |
| `0x750` | QUERY_VPORT_STATE |
| `0x751` | MODIFY_VPORT_STATE |
| `0x754` | QUERY_NIC_VPORT_CONTEXT |
| `0x755` | MODIFY_NIC_VPORT_CONTEXT |
| `0x761` | SET_ROCE_ADDRESS |
| `0x762` | QUERY_HCA_VPORT_CONTEXT |
| `0x765` | QUERY_HCA_VPORT_PKEY |
| `0x76f` | QUERY_VNIC_ENV |
| `0x770` | QUERY_VPORT_COUNTER |
| `0x771` | ALLOC_Q_COUNTER |
| `0x772` | DEALLOC_Q_COUNTER |
| `0x773` | QUERY_Q_COUNTER |
| `0x800` | ALLOC_PD |
| `0x801` | DEALLOC_PD |
| `0x802` | ALLOC_UAR |
| `0x803` | DEALLOC_UAR |
| `0x805` | ACCESS_REG |
| `0x806` | ATTACH_TO_MCG |
| `0x807` | DETACH_FROM_MCG |
| `0x80e` | ALLOC_XRCD |
| `0x80f` | DEALLOC_XRCD |
| `0x816` | ALLOC_TRANSPORT_DOMAIN |
| `0x817` | DEALLOC_TRANSPORT_DOMAIN |
| `0x829` | SET_L2_TABLE_ENTRY |
| `0x82b` | DELETE_L2_TABLE_ENTRY |
| `0x900` | CREATE_TIR |
| `0x901` | MODIFY_TIR |
| `0x902` | DESTROY_TIR |
| `0x904` | CREATE_SQ |
| `0x905` | MODIFY_SQ |
| `0x906` | DESTROY_SQ |
| `0x907` | QUERY_SQ |
| `0x908` | CREATE_RQ |
| `0x909` | MODIFY_RQ |
| `0x90a` | DESTROY_RQ |
| `0x90b` | QUERY_RQ |
| `0x90c` | CREATE_RMP |
| `0x90d` | MODIFY_RMP |
| `0x90e` | DESTROY_RMP |
| `0x90f` | QUERY_RMP |
| `0x912` | CREATE_TIS |
| `0x913` | MODIFY_TIS |
| `0x914` | DESTROY_TIS |
| `0x916` | CREATE_RQT |
| `0x917` | MODIFY_RQT |
| `0x918` | DESTROY_RQT |
| `0x92f` | SET_FLOW_TABLE_ROOT |
| `0x930` | CREATE_FLOW_TABLE |
| `0x931` | DESTROY_FLOW_TABLE |
| `0x933` | CREATE_FLOW_GROUP |
| `0x934` | DESTROY_FLOW_GROUP |
| `0x936` | SET_FLOW_TABLE_ENTRY |
| `0x938` | DELETE_FLOW_TABLE_ENTRY |
| `0x93c` | MODIFY_FLOW_TABLE |

## Registers of the port

The command ACCESS_REG reaches these, and [those of the firmware](firmware-registers.md).

| Code | Name |
| --- | --- |
| `0x5001` | PCAP |
| `0x5002` | PMLP |
| `0x5003` | PMTU |
| `0x5004` | PTYS |
| `0x5006` | PAOS |
| `0x5007` | PFCC |
| `0x5008` | PPCNT |
| `0x507f` | PCAM |
| `0x6001` | NODE_DESC |
| `0x7004` | HOST_ENDIANNESS |
