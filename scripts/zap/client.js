// ZAP HTTP sender script. Asks for a new connection per request, because hook.py's
// relay gives each connection its own client address, and tags active-scan
// requests in the app log.
var ACTIVE_SCANNER = 2; // HttpSender.ACTIVE_SCANNER_INITIATOR

function sendingRequest(msg, initiator, helper) {
  var header = msg.getRequestHeader();
  header.setHeader("Connection", "close");
  header.setHeader("X-Request-ID", initiator == ACTIVE_SCANNER ? "zap-attack" : "zap-other");
}

function responseReceived(msg, initiator, helper) {}
