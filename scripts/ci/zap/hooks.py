"""ZAP API scan hook: authenticate every request with the superadmin key.

zap-api-scan.py imports this module and calls ``zap_started`` after the scan
session starts. Registering a REQ_HEADER replacer makes the scan act with the
same X-API-Key the gateway accepts for superadmin access, so protected routes
are exercised instead of being rejected at the auth layer.
"""

import os


def zap_started(zap, target):
    """Add an X-API-Key request-header replacer using ZAP_API_KEY.

    :param zap: ZAP API client passed by zap-api-scan.py.
    :param target: scan target URL (unused).
    """
    key = os.environ["ZAP_API_KEY"]
    zap.replacer.add_rule(
        description="api-key",
        enabled=True,
        matchtype="REQ_HEADER",
        matchregex=False,
        matchstring="X-API-Key",
        replacement=key,
    )
