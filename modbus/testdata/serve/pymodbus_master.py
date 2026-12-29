"""Somebody else's Modbus RTU master against `naut modbus serve --serial`.

    python3 pymodbus_master.py /tmp/ttySIM

The port is the other end of a pty pair from the server's (socat). A pty
carries no baud rate or parity, and pyserial refuses a parity bit on one.
Exits nonzero at the first answer that is not the seeded manifest's.
"""

import sys

from pymodbus.client import ModbusSerialClient
from pymodbus.exceptions import ModbusIOException


def ok(reply):
    assert not reply.isError(), reply
    return reply


def main():
    client = ModbusSerialClient(port=sys.argv[1], baudrate=19200, parity="N", stopbits=1,
                                timeout=2, retries=0)
    assert client.connect(), "no connection"

    assert ok(client.read_holding_registers(0, count=1, device_id=3)).registers == [0xFB2E]
    assert ok(client.read_coils(0, count=1, device_id=3)).bits[0] is True
    assert ok(client.read_discrete_inputs(0, count=1, device_id=3)).bits[0] is False
    assert ok(client.read_input_registers(0, count=1, device_id=4)).registers == [500]

    ok(client.write_register(1, 7, device_id=3))
    ok(client.write_registers(2, [8, 9], device_id=3))
    assert ok(client.read_holding_registers(1, count=3, device_id=3)).registers == [7, 8, 9]
    ok(client.write_coil(1, True, device_id=3))
    ok(client.write_coils(2, [True, False, True], device_id=3))
    assert ok(client.read_coils(1, count=4, device_id=3)).bits[:4] == [True, True, False, True]

    # A refusal is read as one: two registers from the last address run past
    # the address space.
    reply = client.read_holding_registers(65535, count=2, device_id=3)
    assert reply.isError() and reply.exception_code == 2, reply

    # No such unit on the bus: nothing answers, and the next request is served.
    try:
        reply = client.read_holding_registers(0, count=1, device_id=9)
        raise AssertionError(f"unit 9 answered: {reply}")
    except ModbusIOException:
        pass
    assert ok(client.read_holding_registers(0, count=1, device_id=3)).registers == [0xFB2E]

    # A broadcast is taken by every unit and answered by none.
    client.write_register(10, 42, device_id=0, no_response_expected=True)
    assert ok(client.read_holding_registers(10, count=1, device_id=3)).registers == [42]
    assert ok(client.read_holding_registers(10, count=1, device_id=4)).registers == [42]
    client.close()
    print("pymodbus master: all answers as seeded")


if __name__ == "__main__":
    main()
