"""Access the operation surface advertised by a current service's OpenAPI schema."""
import argparse
import base64
import json
import re
from urllib.parse import urlencode

from app.config import config
from app.commands._common import request, ToolServiceHTTPError, control_preflight, computer_response_failed


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--service', required=True, choices=('computer', 'browser', 'terminal'))
    parser.add_argument('--method', required=True, choices=('GET', 'POST', 'DELETE', 'PUT', 'PATCH'))
    parser.add_argument('--path', required=True)
    parser.add_argument('--json', dest='body')
    parser.add_argument('--param', action='append', default=[])
    args = parser.parse_args()
    if not args.path.startswith('/') or any(x in args.path for x in ('?', '#', '://', '..')):
        parser.error('--path must be a service-relative path; use --param for query fields')
    try:
        payload = json.loads(args.body) if args.body else None
    except ValueError as exc:
        parser.error(str(exc))
    params = []
    for item in args.param:
        k, sep, v = item.partition('=')
        if not sep or not k:
            parser.error('--param requires KEY=VALUE')
        params.append((k, v))
    base = {'computer': config.services.computer_use_url, 'browser': config.services.browser_url,
            'terminal': config.services.terminal_use_url}[args.service]
    try:
        if args.path != '/openapi.json':
            schema = request('GET', base + '/openapi.json')
            supported = any(args.method.lower() in methods and re.fullmatch(
                re.sub(r'\\\{[^}]+\\\}', '[^/]+', re.escape(path)), args.path)
                for path, methods in schema['paths'].items())
            if not supported:
                parser.error('Operation is not advertised by the current service schema')
        blocked = control_preflight(args.method != 'GET')
        if blocked:
            print(json.dumps(blocked))
            raise SystemExit(2)
        url = base + args.path + ('?' + urlencode(params) if params else '')
        binary = args.service == 'computer' and args.path.startswith('/artifacts/')
        result = request(args.method, url, json_payload=payload, binary=binary)
        if binary:
            result = {'encoding': 'base64', 'data': base64.b64encode(result).decode()}
        print(json.dumps({'status_code': 200, 'body': result}))
        if args.service == 'computer' and not binary and computer_response_failed(result):
            raise SystemExit(1)
    except ToolServiceHTTPError as exc:
        print(json.dumps({'status_code': exc.status_code, 'body': exc.payload}))
        raise SystemExit(1)


if __name__ == '__main__':
    main()
