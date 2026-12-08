import example from '../../../../docs/examples/tplink-easymesh-network-checks.json';

export const dynamic = 'force-static';

export function GET() {
  return Response.json(example);
}
