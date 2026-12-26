"""A till's form, full screen: till.py FILE KINDS...   What is saved goes to FILE."""
import curses, json, random, sys

def main(w):
    out, kinds = sys.argv[1], sys.argv[2:]
    saved, names = [], ['Name', 'Quantity', 'Price', 'Kind']
    curses.raw(); w.keypad(True)
    new = lambda: ['', '', '', random.randrange(len(kinds))]
    v, at, code, typed, say = new(), 0, '', '', 'New order'
    while True:
        w.erase(); w.addstr(0, 2, f'TILL   {len(saved)} saved', curses.A_BOLD)
        for i, n in enumerate(names):
            w.addstr(2 + i, 2, f'{">" if i == at and not code else " "} {n:10}' + (f'< {kinds[v[3]]} >' if i == 3 else v[i]))
        w.addstr(7, 2, say)
        w.addstr(9, 2, f'Type {code} and Return to confirm: {typed}' if code else 'Tab: next field  Left/Right: another kind  Ctrl-S: save  Esc: empty the form')
        w.refresh(); k = w.get_wch()
        if code:
            if k in ('\n', '\r'):
                if typed == code:
                    saved.append([v[0], int(v[1]), v[2], kinds[v[3]]]); json.dump(saved, open(out, 'w')); say = f'Saved: {v[0]}'; v, at = new(), 0
                else:
                    say = 'Wrong code: not saved'
                code = typed = ''
            elif k in ('\x7f', curses.KEY_BACKSPACE): typed = typed[:-1]
            elif isinstance(k, str) and k.isprintable(): typed += k
        elif k in ('\t', '\n', '\r', curses.KEY_DOWN): at = (at + 1) % 4
        elif k in (curses.KEY_BTAB, curses.KEY_UP): at = (at - 1) % 4
        elif k in (curses.KEY_LEFT, curses.KEY_RIGHT) and at == 3: v[3] = (v[3] + (1 if k == curses.KEY_RIGHT else -1)) % len(kinds)
        elif k == '\x1b': v, at, say = new(), 0, 'New order'
        elif k == '\x13':
            whole, _, cents = v[2].partition(',')
            if not v[0].strip(): say, at = 'A name is missing', 0
            elif not v[1].isdigit(): say, at = 'Quantity: a whole number', 1
            elif not (whole.isdigit() and len(cents) == 2 and cents.isdigit()): say, at = 'Price: with a comma and two digits, as 2,50', 2
            else: code = str(random.randrange(1000, 9999))
        elif k in ('\x7f', curses.KEY_BACKSPACE) and at < 3: v[at] = v[at][:-1]
        elif isinstance(k, str) and k.isprintable() and at < 3: v[at] += k

curses.wrapper(main)
