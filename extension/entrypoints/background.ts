import { createChatScheduler } from '../lib/chat-scheduler';
import { startGateway } from '../lib/gateway';

export default defineBackground(() => {
  startGateway(createChatScheduler());
});
