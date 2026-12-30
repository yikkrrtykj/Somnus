//! The objects that are read. None is guessed: each is a standard one or one
//! of the maker's that Somnus has always read.

// SNMPv2-MIB, IF-MIB
pub const SYS_DESCR: &[u32] = &[1, 3, 6, 1, 2, 1, 1, 1, 0];
pub const SYS_OBJECT_ID: &[u32] = &[1, 3, 6, 1, 2, 1, 1, 2, 0];
pub const SYS_UP_TIME: &[u32] = &[1, 3, 6, 1, 2, 1, 1, 3, 0];
pub const SYS_NAME: &[u32] = &[1, 3, 6, 1, 2, 1, 1, 5, 0];
pub const SYS_SERVICES: &[u32] = &[1, 3, 6, 1, 2, 1, 1, 7, 0];
pub const IF_NUMBER: &[u32] = &[1, 3, 6, 1, 2, 1, 2, 1, 0];
/// Moves when an interface is added or removed.
pub const IF_TABLE_LAST_CHANGE: &[u32] = &[1, 3, 6, 1, 2, 1, 31, 1, 5, 0];
pub const IF_INDEX: &[u32] = &[1, 3, 6, 1, 2, 1, 2, 2, 1, 1];
pub const IF_DESCR: &[u32] = &[1, 3, 6, 1, 2, 1, 2, 2, 1, 2];
pub const IF_TYPE: &[u32] = &[1, 3, 6, 1, 2, 1, 2, 2, 1, 3];
pub const IF_ADMIN_STATUS: &[u32] = &[1, 3, 6, 1, 2, 1, 2, 2, 1, 7];
pub const IF_OPER_STATUS: &[u32] = &[1, 3, 6, 1, 2, 1, 2, 2, 1, 8];
pub const IF_IN_ERRORS: &[u32] = &[1, 3, 6, 1, 2, 1, 2, 2, 1, 14];
pub const IF_OUT_ERRORS: &[u32] = &[1, 3, 6, 1, 2, 1, 2, 2, 1, 20];
pub const IF_NAME: &[u32] = &[1, 3, 6, 1, 2, 1, 31, 1, 1, 1, 1];
pub const IF_HIGH_SPEED: &[u32] = &[1, 3, 6, 1, 2, 1, 31, 1, 1, 1, 15];
pub const IF_ALIAS: &[u32] = &[1, 3, 6, 1, 2, 1, 31, 1, 1, 1, 18];

// EtherLike-MIB
pub const DOT3_STATS: &[u32] = &[1, 3, 6, 1, 2, 1, 10, 7, 2, 1];
pub const DOT3_DUPLEX: &[u32] = &[1, 3, 6, 1, 2, 1, 10, 7, 2, 1, 19];

// Which make it is, by the start of sysObjectID
pub const CISCO: &[u32] = &[1, 3, 6, 1, 4, 1, 9];
pub const HILLSTONE: &[u32] = &[1, 3, 6, 1, 4, 1, 28557];
/// HILLSTONE-SYSTEM-MIB, of the unit that answers.
pub const HILLSTONE_SERIAL: &[u32] = &[1, 3, 6, 1, 4, 1, 28557, 2, 2, 1, 1, 0];

// Aggregates: IF-MIB, IEEE8023-LAG-MIB, CISCO-PAGP-MIB
pub const IF_STACK_STATUS: &[u32] = &[1, 3, 6, 1, 2, 1, 31, 1, 2, 1, 3];
pub const LAG_ATTACHED: &[u32] = &[1, 2, 840, 10006, 300, 43, 1, 2, 1, 1, 13];
pub const LAG_KEY: &[u32] = &[1, 2, 840, 10006, 300, 43, 1, 1, 1, 1, 6];
pub const LAG_PORT_KEY: &[u32] = &[1, 2, 840, 10006, 300, 43, 1, 2, 1, 1, 4];
pub const PAGP_GROUP: &[u32] = &[1, 3, 6, 1, 4, 1, 9, 9, 98, 1, 1, 1, 1, 8];

// ENTITY-MIB
pub const ENT_LAST_CHANGE: &[u32] = &[1, 3, 6, 1, 2, 1, 47, 1, 4, 1, 0];
pub const ENT_DESCR: &[u32] = &[1, 3, 6, 1, 2, 1, 47, 1, 1, 1, 1, 2];
pub const ENT_CONTAINED: &[u32] = &[1, 3, 6, 1, 2, 1, 47, 1, 1, 1, 1, 4];
pub const ENT_CLASS: &[u32] = &[1, 3, 6, 1, 2, 1, 47, 1, 1, 1, 1, 5];
pub const ENT_REL_POS: &[u32] = &[1, 3, 6, 1, 2, 1, 47, 1, 1, 1, 1, 6];
pub const ENT_NAME: &[u32] = &[1, 3, 6, 1, 2, 1, 47, 1, 1, 1, 1, 7];
pub const ENT_SERIAL: &[u32] = &[1, 3, 6, 1, 2, 1, 47, 1, 1, 1, 1, 11];
pub const ENT_MODEL: &[u32] = &[1, 3, 6, 1, 2, 1, 47, 1, 1, 1, 1, 13];
pub const ENT_ALIAS: &[u32] = &[1, 3, 6, 1, 2, 1, 47, 1, 3, 2, 1, 2];

// CISCO-STACKWISE-MIB
pub const STACK_RING: &[u32] = &[1, 3, 6, 1, 4, 1, 9, 9, 500, 1, 1, 3, 0];
pub const STACK_NUMBER: &[u32] = &[1, 3, 6, 1, 4, 1, 9, 9, 500, 1, 2, 1, 1, 1];
pub const STACK_ROLE: &[u32] = &[1, 3, 6, 1, 4, 1, 9, 9, 500, 1, 2, 1, 1, 3];
pub const STACK_STATE: &[u32] = &[1, 3, 6, 1, 4, 1, 9, 9, 500, 1, 2, 1, 1, 6];

// LLDP-MIB, CISCO-CDP-MIB
pub const LLDP_CHASSIS_SUBTYPE: &[u32] = &[1, 0, 8802, 1, 1, 2, 1, 3, 1, 0];
pub const LLDP_CHASSIS: &[u32] = &[1, 0, 8802, 1, 1, 2, 1, 3, 2, 0];
pub const LLDP_PORT_SUBTYPE: &[u32] = &[1, 0, 8802, 1, 1, 2, 1, 3, 7, 1, 2];
pub const LLDP_PORT: &[u32] = &[1, 0, 8802, 1, 1, 2, 1, 3, 7, 1, 3];
pub const LLDP_PORT_DESCR: &[u32] = &[1, 0, 8802, 1, 1, 2, 1, 3, 7, 1, 4];
pub const LLDP_REM_CHASSIS_SUBTYPE: &[u32] = &[1, 0, 8802, 1, 1, 2, 1, 4, 1, 1, 4];
pub const LLDP_REM_CHASSIS: &[u32] = &[1, 0, 8802, 1, 1, 2, 1, 4, 1, 1, 5];
pub const LLDP_REM_PORT_SUBTYPE: &[u32] = &[1, 0, 8802, 1, 1, 2, 1, 4, 1, 1, 6];
pub const LLDP_REM_PORT: &[u32] = &[1, 0, 8802, 1, 1, 2, 1, 4, 1, 1, 7];
pub const LLDP_REM_PORT_DESCR: &[u32] = &[1, 0, 8802, 1, 1, 2, 1, 4, 1, 1, 8];
pub const LLDP_REM_NAME: &[u32] = &[1, 0, 8802, 1, 1, 2, 1, 4, 1, 1, 9];
pub const CDP_RUN: &[u32] = &[1, 3, 6, 1, 4, 1, 9, 9, 23, 1, 3, 1, 0];
pub const CDP_ADDRESS: &[u32] = &[1, 3, 6, 1, 4, 1, 9, 9, 23, 1, 2, 1, 1, 4];
pub const CDP_DEVICE: &[u32] = &[1, 3, 6, 1, 4, 1, 9, 9, 23, 1, 2, 1, 1, 6];
pub const CDP_PORT: &[u32] = &[1, 3, 6, 1, 4, 1, 9, 9, 23, 1, 2, 1, 1, 7];

// BRIDGE-MIB, Q-BRIDGE-MIB
pub const BRIDGE_ADDRESS: &[u32] = &[1, 3, 6, 1, 2, 1, 17, 1, 1, 0];
pub const BRIDGE_PORTS: &[u32] = &[1, 3, 6, 1, 2, 1, 17, 1, 2, 0];
pub const BRIDGE_PORT_IF: &[u32] = &[1, 3, 6, 1, 2, 1, 17, 1, 4, 1, 2];
pub const QFDB_PORT: &[u32] = &[1, 3, 6, 1, 2, 1, 17, 7, 1, 2, 2, 1, 2];
pub const QFDB_STATUS: &[u32] = &[1, 3, 6, 1, 2, 1, 17, 7, 1, 2, 2, 1, 3];
pub const FDB_PORT: &[u32] = &[1, 3, 6, 1, 2, 1, 17, 4, 3, 1, 2];
pub const FDB_STATUS: &[u32] = &[1, 3, 6, 1, 2, 1, 17, 4, 3, 1, 3];
/// CISCO-VLAN-MEMBERSHIP-MIB: the VLAN of an access port, by ifIndex.
pub const VM_VLAN: &[u32] = &[1, 3, 6, 1, 4, 1, 9, 9, 68, 1, 2, 2, 1, 2];

// IP-MIB
pub const ARP_PHYSICAL: &[u32] = &[1, 3, 6, 1, 2, 1, 4, 35, 1, 4];
pub const ARP_PHYSICAL_TYPE: &[u32] = &[1, 3, 6, 1, 2, 1, 4, 35, 1, 6];
pub const ARP_MEDIA: &[u32] = &[1, 3, 6, 1, 2, 1, 4, 22, 1, 2];
pub const ARP_MEDIA_TYPE: &[u32] = &[1, 3, 6, 1, 2, 1, 4, 22, 1, 4];
pub const ADDRESS_IF: &[u32] = &[1, 3, 6, 1, 2, 1, 4, 20, 1, 2];
pub const ADDRESS_MASK: &[u32] = &[1, 3, 6, 1, 2, 1, 4, 20, 1, 3];
/// Only default routes, however large the routing table.
pub const CIDR_HOP: &[u32] = &[1, 3, 6, 1, 2, 1, 4, 24, 4, 1, 4, 0, 0, 0, 0, 0, 0, 0, 0];
pub const CIDR_IF: &[u32] = &[1, 3, 6, 1, 2, 1, 4, 24, 4, 1, 5, 0, 0, 0, 0, 0, 0, 0, 0];
pub const ROUTE_HOP: &[u32] = &[1, 3, 6, 1, 2, 1, 4, 21, 1, 7, 0, 0, 0, 0];
pub const ROUTE_IF: &[u32] = &[1, 3, 6, 1, 2, 1, 4, 21, 1, 2, 0, 0, 0, 0];

// CISCO-ENTITY-SENSOR-MIB, ENTITY-SENSOR-MIB: type, scale, precision, value, status
pub const SENSOR: &[u32] = &[1, 3, 6, 1, 4, 1, 9, 9, 91, 1, 1, 1, 1];
pub const SENSOR_STD: &[u32] = &[1, 3, 6, 1, 2, 1, 99, 1, 1, 1];

// CISCO-ENVMON-MIB
pub const TEMP_DESCR: &[u32] = &[1, 3, 6, 1, 4, 1, 9, 9, 13, 1, 3, 1, 2];
pub const TEMP_VALUE: &[u32] = &[1, 3, 6, 1, 4, 1, 9, 9, 13, 1, 3, 1, 3];
pub const TEMP_LIMIT: &[u32] = &[1, 3, 6, 1, 4, 1, 9, 9, 13, 1, 3, 1, 4];
pub const TEMP_STATE: &[u32] = &[1, 3, 6, 1, 4, 1, 9, 9, 13, 1, 3, 1, 6];
pub const FAN_DESCR: &[u32] = &[1, 3, 6, 1, 4, 1, 9, 9, 13, 1, 4, 1, 2];
pub const FAN_STATE: &[u32] = &[1, 3, 6, 1, 4, 1, 9, 9, 13, 1, 4, 1, 3];
pub const SUPPLY_DESCR: &[u32] = &[1, 3, 6, 1, 4, 1, 9, 9, 13, 1, 5, 1, 2];
pub const SUPPLY_STATE: &[u32] = &[1, 3, 6, 1, 4, 1, 9, 9, 13, 1, 5, 1, 3];

// POWER-ETHERNET-MIB, CISCO-POWER-ETHERNET-EXT-MIB
pub const POE_STATUS: &[u32] = &[1, 3, 6, 1, 2, 1, 105, 1, 1, 1, 6];
pub const POE_WATTS: &[u32] = &[1, 3, 6, 1, 2, 1, 105, 1, 3, 1, 1, 2];
pub const POE_STATE: &[u32] = &[1, 3, 6, 1, 2, 1, 105, 1, 3, 1, 1, 3];
pub const POE_USED: &[u32] = &[1, 3, 6, 1, 2, 1, 105, 1, 3, 1, 1, 4];
/// Milliwatts, and the entity of the port.
pub const POE_PORT_USED: &[u32] = &[1, 3, 6, 1, 4, 1, 9, 9, 402, 1, 2, 1, 9];
pub const POE_PORT_ENTITY: &[u32] = &[1, 3, 6, 1, 4, 1, 9, 9, 402, 1, 2, 1, 11];
