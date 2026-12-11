package command

import (
	"fmt"
	"testing"

	"github.com/joeycumines/one-shot-man/internal/command/prsplittest"
)

// Raw capture operations and manager requests have separate native workers.
// Calling raw close first does not guarantee that it enters native Close first.
// The native Close tests pin its shared completion; this test pins how the real
// TUI chunks use that completion when a late registration wins the native race.
func TestChunk16c_LateRegistrationSharesCloseCompletion(t *testing.T) {
	if testing.Short() {
		t.Skip("creates a JavaScript TUI engine")
	}
	for _, mode := range []string{"interactive", "oneshot"} {
		for _, action := range []string{"reset", "cancel"} {
			for _, fail := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%s/fail_%t", mode, action, fail), func(t *testing.T) {
					eval := prsplittest.NewTUIEngineWithHelpers(t)
					got, err := eval(fmt.Sprintf(`(async function() {
                        var mode=%q, action=%q, fail=%t;
                        setupPlanCache();
                        prSplit._state.planCache.sourceBranch='';
                        prSplit._state.planCache.splits=[{name:'split/one',files:['a.go']}];
                        prSplit.runtime.verifyCommand='make test';
                        var releaseRegistration, admitRaw, releaseClose, rejectClose, rawEntered, nativeEntered;
                        var registration=new Promise(function(resolve){releaseRegistration=resolve;});
                        var rawAdmission=new Promise(function(resolve){admitRaw=resolve;});
                        var firstClose=new Promise(function(resolve,reject){releaseClose=resolve;rejectClose=reject;});
                        var rawReady=new Promise(function(resolve){rawEntered=resolve;});
                        var nativeReady=new Promise(function(resolve){nativeEntered=resolve;});
                        var nativeStarted=false, nativeFinished=false, live=false, rawCalls=0, nativeCalls=0, unregisters=0, removes=0;
                        firstClose.then(function(){nativeFinished=true;},function(){nativeFinished=true;});
                        function nativeClose() {
                            nativeCalls++;
                            if(!nativeStarted){nativeStarted=true;nativeEntered();}
                            return firstClose;
                        }
                        var session={start:function(){},isDone:function(){return false;},exitCode:function(){return -1;},
                            screen:function(){return '';},output:function(){return '';},
                            close:function(){
                                rawCalls++;
                                return rawAdmission.then(function(){
                                    var completion=nativeClose();
                                    rawEntered();
                                    return completion;
                                });
                            }};
                        var oldMux=globalThis.tuiMux, oldWarn=log.warn, warnings=[];
                        globalThis.tuiMux={
                            register:function(candidate,target,options){
                                if(candidate!==session||!options.remainOnExit)throw new Error('incorrect registration ownership');
                                return registration;
                            },
                            unregister:function(id){
                                if(id!==42||!live)throw new Error('incorrect registration disposal');
                                unregisters++;
                                // Manager.Unregister calls native Close directly; it does
                                // not wait for the raw capture binding's order chain.
                                return nativeClose().then(function(){live=false;},function(error){live=false;throw error;});
                            }
                        };
                        log.warn=function(event,fields){warnings.push({event:event,fields:fields});};
                        prSplit.canSpawnInteractiveShell=function(){return mode==='interactive';};
                        prSplit.prepareVerifyWorktree=function(){return {dir:'/repo',worktreeDir:'/owned/registered'};};
                        prSplit.spawnShellSession=function(){return session;};
                        prSplit.startVerifySession=function(){return {session:session,dir:'/repo',worktreeDir:'/owned/registered',startTime:Date.now()};};
                        prSplit.cleanupVerifyWorktree=function(dir,path){
                            if(dir!=='/repo'||path!=='/owned/registered')throw new Error('incorrect worktree owner');
                            if(!nativeFinished)throw new Error('removed before native teardown finished');
                            removes++;
                        };
                        prSplit.persistence={cleanup:function(){return Promise.resolve();}};
                        var s=initState('BRANCH_BUILDING');
                        s.isProcessing=true;s.verifyingIdx=0;s.verificationResults=[];s.verifyOutput={};
                        try {
                            prSplit._runVerifyBranch(s);
                            if(s.activeVerifySession!==session)return 'raw session was not available during registration';
                            if(action==='reset')prSplit._startExecution(s);
                            else prSplit._updateConfirmCancel({type:'Key',key:'y'},s);
                            var cleanup=s._verifyPaneCleanupPromise;
                            if(rawCalls!==1||!cleanup||!s._verifyPaneCleanupPending)return 'cleanup did not begin during pending registration';
                            live=true;releaseRegistration(42);
                            await nativeReady;
                            if(unregisters!==1||nativeCalls!==1)return 'late unregister did not enter native Close first';
                            admitRaw();await rawReady;
                            // A subsequent loop turn is a barrier for every pending
                            // promise callback; no wall-clock sleep decides the race.
                            await new Promise(function(resolve){setTimeout(resolve,0);});
                            if(nativeCalls!==2||removes||!s._verifyPaneCleanupPending||!prSplit._paneCleanupPending(s))return 'concurrent raw close released cleanup early';
                            if(fail)rejectClose(new Error('native child termination was not confirmed'));
                            else releaseClose();
                            var result=await cleanup;
                            await prSplit._waitForPaneOperations(s);
                            if(live||s._verifyPaneCleanupPending||s.activeVerifySession!==null)return 'completed cleanup retained a stale registration';
                            if(fail){
                                if(removes||!result||!result.cleanupFailed||!result.worktreeRetained||result.worktreeDir!=='/owned/registered'||
                                    result.error.indexOf('termination was not confirmed')<0)return 'first close failure did not retain its worktree: '+JSON.stringify(result);
                                if(!warnings.some(function(w){return w.event==='verify cleanup failed'&&w.fields.worktreeDir==='/owned/registered';}))return 'cleanup failure was not observable';
                            }else if(removes!==1||result||warnings.length)return 'confirmed close did not permit ordinary removal';
                            return 'OK';
                        } finally {
                            admitRaw();releaseRegistration(42);releaseClose();
                            globalThis.tuiMux=oldMux;log.warn=oldWarn;
                        }
                    })()`, mode, action, fail))
					if err != nil {
						t.Fatal(err)
					}
					if got != "OK" {
						t.Fatal(got)
					}
				})
			}
		}
	}
}
