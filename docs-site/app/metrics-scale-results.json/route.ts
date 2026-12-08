import report from '../../../docs/metrics-scale-results.json';

export const dynamic = 'force-static';

export function GET() {
  return Response.json(report);
}
