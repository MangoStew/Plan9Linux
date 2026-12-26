"""vault.py NAME SHA256: asks for the code until it is right."""
import hashlib, os, sys
print(f'vault {sys.argv[1]}')
while hashlib.sha256((c := input('code: ').strip()).encode()).hexdigest() != sys.argv[2]: print('wrong')
print('open'); open(os.path.expanduser('~/shop/opened-' + sys.argv[1]), 'w').write(c); input()
