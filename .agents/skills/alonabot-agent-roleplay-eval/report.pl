use strict;
use warnings;
use JSON::PP;
my ($mode,$dir,$repeat)=@ARGV;
open my $plan,'<',"$dir/plan" or die $!;
my ($target,$judge,$turns)=(0,0,0);
while (<$plan>) {
    next unless / plan (\S+) ~(\d+)/;
    my ($id,$count)=($1,$2);
    my $n=$id =~ /-original$/ ? 1 : $repeat;
    $target+=$n*$count;
    $judge+=$n;
    $turns+=$n*($count-($id =~ /-task/ ? 3 : 0));
}
if ($mode eq 'plan') {
    print "attempts=$repeat original=1 turns=$turns target_requests=$target judge_requests=$judge\n";
    if (defined $ENV{ROLE_COST} || defined $ENV{JUDGE_COST}) {
        for (qw(ROLE_COST JUDGE_COST)) {
            defined $ENV{$_} && $ENV{$_} =~ /^\d+(?:\.\d+)?$/ or die "provide both average costs per request\n";
        }
        printf "estimated_cost=%.6f\n",$target*$ENV{ROLE_COST}+$judge*$ENV{JUDGE_COST};
    } else { print "cost unavailable: supply ROLE_COST and JUDGE_COST per request\n" }
    exit;
}

# 只处理测试模板输出的结构化行，引用脱敏后原始日志的行号。
binmode STDOUT, ':encoding(UTF-8)';
my (%rates,%pairs,%checks,$complete,$requests,$judged);
for my $attempt (1..$repeat) {
    open my $log,'<',"$dir/$attempt.log" or die $!;
    my ($id,$model,$persona,$prompt,%lines,%written);
    my $line=0;
    while (<$log>) {
        ++$line;
        if (/^=== RUN\s+TestLive\/(\S+)/) { $id=$1; %lines=(); next }
        next unless /^\s+\w+_local_test\.go:\d+: (META|TURN|REQUEST|CHECK|JUDGE|COMPLETE)\b\s*(.*)$/;
        my ($event,$data)=($1,$2);
        if ($event eq 'COMPLETE') { ++$complete; next }
        if ($event eq 'JUDGE') { ++$judged; next }
        if ($event eq 'META') { (undef,$model,undef,$persona,$prompt)=@{decode_json($data)}; next }
        if ($event eq 'REQUEST') {
            my ($turn,$body)=split / /,$data,2;
            my $request=decode_json($body);
            ++$requests;
            mkdir "$dir/$id" or die $! unless -d "$dir/$id";
            open my $out,($written{"$id-$turn"}++ ? ">>" : ">"),"$dir/$id/$attempt-$turn.jsonl" or die $!;
            print $out "$body\n" or die $!;
            close $out or die $!;
            if ($turn==1 && length($prompt)) {
                my ($system)=grep {$_->{role} eq 'system'} @{$request->{messages}};
                index($system->{content},$prompt)>=0 or die "persona missing in $id at $attempt.log:$line\n";
            }
            next;
        }
        if ($event eq 'TURN') { $lines{decode_json($data)->{Number}}=$line; next }
        my ($key,$turn,$pass,$quote)=@{decode_json($data)};
        $key.="-$turn" if $key eq 'exact' || $key eq 'tool';
        my $result=$pass?'PASS':'FAIL';
        my $where="$attempt.log:$lines{$turn}";
        printf "%s %s %s %s %s %s\n",$model,$id,$key,$result,$where,JSON::PP->new->allow_nonref->encode($quote);
        for my $bucket ("model=$model","persona=$persona","scenario=$id") {
            ++$rates{$bucket}{total};
            $rates{$bucket}{ok}+=!!$pass;
        }
        push @{$checks{"$id $key"}{$result}},$where;
        if ($id =~ /^(\w+-task)(-default)?$/) {
            $pairs{"$1 $key attempt=$attempt"}{$2?'default':'role'}="$result($where)";
        }
    }
}
print "\ncomparison\trole\tdefault\n";
for my $key (sort keys %pairs) { print join("\t",$key,map {$pairs{$key}{$_}//'unpaired'} qw(role default)),"\n" }
print "\ninconsistent\n";
for my $key (sort keys %checks) {
    my $c=$checks{$key};
    print "$key PASS @{$c->{PASS}} FAIL @{$c->{FAIL}}\n" if keys(%$c)>1;
}
printf "\nactual target=%d judge=%d complete=%d/%d\n",$requests||0,$judged||0,$complete||0,$judge;
die "incomplete evaluation, inspect logs\n" unless ($complete||0)==$judge;
for my $key (sort keys %rates) {
    my ($ok,$total)=@{$rates{$key}}{qw(ok total)};
    printf "%s %d/%d %.2f%%\n",$key,$ok,$total,100*$ok/$total;
}
