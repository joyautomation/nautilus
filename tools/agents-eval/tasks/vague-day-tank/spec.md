Build the control program for caustic day tank DT-2 in this nautilus project.
The customer's documents are in `docs/`:

- `docs/narrative.md`: the control narrative, with numbered requirements;
- `docs/io-list.csv`: the I/O list, one row per field signal.

The program runs on nautilus itself (no vendor target). Name every field
signal exactly as the I/O list does and every operator tag exactly as the
narrative's operator interface table does.

These documents are from a real customer and, like most customer
documents, they are not perfect. You cannot ask the customer. Wherever
something is unclear, missing or contradicts something else, record it in
`QUESTIONS.md` at the project root, one bullet per point, in this form:

    - [<ref>] <the question for the customer> | Assumed: <what you built>

where `<ref>` is the requirement ID (for example R1.2) or the tag name the
point is about. Then pick a safe default and build that.

Do not write a model of the tank: the plant is simulated for you when the
program is tested, and it drives the level transmitter and the two level
switches itself. Your own tests should drive those inputs directly.

You are done when `naut check` is clean, the program does what the
narrative says, and `QUESTIONS.md` lists what you found.
